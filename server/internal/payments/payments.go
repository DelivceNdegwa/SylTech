package payments

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/billing"
)

// Payments is the money side of syld.
type Payments struct {
	DB    *pgxpool.Pool
	Vault *Vault
	Site  string // links in notifications
	Base  string // PUBLIC_BASE_URL: where providers send callbacks
	Debug bool   // development: demo ISPs pay from the pretend phone, nothing is sent
	Hold  bool   // the test server: never contact a payment provider
}

const (
	statusQueued, statusPrompted, statusAwaiting = "queued", "prompted", "awaiting"
	statusMerged, statusPaid, statusFailed       = "merged", "paid", "failed"
	directWindow                                 = 30 * time.Minute // a hotspot customer's time to pay the till
)

var purposeLabel = map[string]string{"test": "Test payment", "isp_invoice": "ISP pays Syltech",
	"subscriber": "Customer pays ISP", "c2b": "Customer paid the paybill"}

// NewToken is an unguessable token (as secrets.token_urlsafe(24)).
func NewToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// cents reads an amount the providers send as a number or a string ("1", 1.0, "99.50").
func cents(v any) (int64, bool) {
	s := strings.TrimSpace(str(v))
	if s == "" {
		return 0, false
	}
	c, err := billing.Cents(s)
	return c, err == nil
}

// kes: 100 -> "1", 60000 -> "600", 9950 -> "99.50", with thousands separators.
func kes(c int64) string {
	m := billing.Money(c)
	return strings.TrimSuffix(m, ".00")
}

// ---- one payment --------------------------------------------------------------------------------------------

// Tx is a payment row (payments_mpesatransaction).
type Tx struct {
	ID, Gateway, Purpose, Reference, Phone, Status string
	ISP, Initiator, Checkout, Receipt              *string
	Amount, Charge                                 int64 // cents; Charge is what the prompt asked for
	TestMode                                       bool
	FailureReason                                  string
	Meta                                           map[string]any
	Created                                        time.Time
}

const txCols = `id::text, gateway, purpose, reference, phone, status, isp_id::text, initiated_by_id::text, checkout_request_id,
	receipt, amount::text, COALESCE(charged_amount, amount)::text, test_mode, failure_reason, meta, created_at`

func scanTx(row pgx.Row) (*Tx, error) {
	t := &Tx{}
	var amount, charge string
	var meta []byte
	if err := row.Scan(&t.ID, &t.Gateway, &t.Purpose, &t.Reference, &t.Phone, &t.Status, &t.ISP, &t.Initiator,
		&t.Checkout, &t.Receipt, &amount, &charge, &t.TestMode, &t.FailureReason, &meta, &t.Created); err != nil {
		return nil, err
	}
	var err error
	if t.Amount, err = billing.Cents(amount); err != nil {
		return nil, err
	}
	if t.Charge, err = billing.Cents(charge); err != nil {
		return nil, err
	}
	t.Meta = map[string]any{}
	_ = json.Unmarshal(meta, &t.Meta)
	return t, nil
}

func lockTx(ctx context.Context, q pgx.Tx, id string) (*Tx, error) {
	return scanTx(q.QueryRow(ctx, `SELECT `+txCols+` FROM payments_mpesatransaction WHERE id = $1 FOR UPDATE`, id))
}

// setMeta merges keys into the payment's meta (nil values delete).
func setMeta(ctx context.Context, q pgx.Tx, t *Tx, add map[string]any) error {
	for k, v := range add {
		if v == nil {
			delete(t.Meta, k)
		} else {
			t.Meta[k] = v
		}
	}
	_, err := q.Exec(ctx, `UPDATE payments_mpesatransaction SET meta = $2 WHERE id = $1`, t.ID, t.Meta)
	return err
}

// after collects what runs once the transaction has committed (texts to customers, fulfilling a matched payment).
type after []func(context.Context)

func (a *after) add(f func(context.Context)) { *a = append(*a, f) }

func (a after) run(ctx context.Context) {
	for _, f := range a {
		f(ctx)
	}
}

// Apply records a provider's outcome once: "0" is paid; any other code failed. meta carries the receipt and
// the amount paid (Daraja's callback items); raw is the callback body to keep.
func (p *Payments) Apply(ctx context.Context, id, code, desc string, meta map[string]any, raw any) error {
	var paid, failedInvoice *Tx
	err := pgx.BeginFunc(ctx, p.DB, func(q pgx.Tx) error {
		t, err := lockTx(ctx, q, id)
		if err != nil {
			return err
		}
		if t.Status == statusPaid || t.Status == statusFailed {
			return nil // already decided
		}
		reason := ""
		receipt := (*string)(nil)
		status := statusFailed
		if code == "0" {
			if r := cut(str(meta["MpesaReceiptNumber"]), 20); r != "" {
				receipt = &r
			}
			var dup bool
			if receipt != nil {
				if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM payments_mpesatransaction WHERE receipt = $1 AND id <> $2)`,
					*receipt, t.ID).Scan(&dup); err != nil {
					return err
				}
			}
			if dup {
				reason = "Duplicate receipt " + *receipt + "."
				receipt = nil
			} else {
				status = statusPaid
				if got, ok := cents(meta["Amount"]); ok && meta["Amount"] != nil && got != t.Charge {
					reason = "Paid KES " + kes(got) + ", expected KES " + kes(t.Charge) + "."
					if !t.TestMode {
						t.Amount = got // record what actually arrived
					}
				}
				if t.TestMode {
					if reason != "" {
						reason += " "
					}
					reason += "Test mode: KES " + kes(t.Charge) + " charged for KES " + kes(t.Amount) + "."
				}
			}
		} else {
			reason = cut(ResultText(code, desc), 255)
		}
		var rawJSON any
		if raw != nil {
			rawJSON = raw
		}
		_, err = q.Exec(ctx, `UPDATE payments_mpesatransaction SET status = $2, result_code = $3, failure_reason = $4,
			receipt = COALESCE($5, receipt), paid_at = CASE WHEN $8::boolean THEN now() ELSE paid_at END,
			amount = $6::numeric, raw_callback = COALESCE($7::jsonb, raw_callback), updated_at = now() WHERE id = $1`,
			t.ID, status, cut(code, 10), cut(reason, 255), receipt, billing.Numeric(t.Amount), rawJSON, status == statusPaid)
		if err != nil {
			return err
		}
		t.Status, t.FailureReason = status, cut(reason, 255)
		if status == statusPaid {
			paid = t
		} else if t.Purpose == "isp_invoice" {
			failedInvoice = t
		}
		return nil
	})
	if err != nil {
		return err
	}
	if paid != nil {
		p.Fulfil(ctx, paid.ID)
	}
	if failedInvoice != nil {
		if err := pgx.BeginFunc(ctx, p.DB, func(q pgx.Tx) error { return invoicePaymentFailed(ctx, q, failedInvoice) }); err != nil {
			slog.Error("invoice payment failure not recorded", "payment", failedInvoice.ID, "err", err)
		}
	}
	return nil
}

// Fulfil delivers what a paid payment bought, exactly once. If delivery fails the error is kept on the payment
// (staff see it) and the loop tries again later; the money is never lost.
func (p *Payments) Fulfil(ctx context.Context, id string) {
	var later after
	err := pgx.BeginFunc(ctx, p.DB, func(q pgx.Tx) error {
		t, err := lockTx(ctx, q, id)
		if err != nil {
			return err
		}
		var done bool
		if err := q.QueryRow(ctx, `SELECT fulfilled_at IS NOT NULL FROM payments_mpesatransaction WHERE id = $1`, id).Scan(&done); err != nil {
			return err
		}
		if t.Status != statusPaid || done {
			return nil
		}
		key := t.Purpose
		if key == "c2b" && t.ISP == nil {
			key = "platform_c2b" // paid to Syltech's own till or paybill: an ISP paying its invoice
		}
		handler := handlers[key]
		if handler == nil {
			_, err := q.Exec(ctx, `UPDATE payments_mpesatransaction SET fulfilled_at = now() WHERE id = $1`, id)
			return err
		}
		var mine after
		herr := pgx.BeginFunc(ctx, q, func(sp pgx.Tx) error { return handler(ctx, p, sp, t, &mine) }) // a savepoint
		if herr != nil {
			slog.Warn("fulfilment failed", "payment", id, "err", herr)
			_, err := q.Exec(ctx, `UPDATE payments_mpesatransaction SET fulfil_error = $2, updated_at = now() WHERE id = $1`,
				id, cut(herr.Error(), 255))
			return err
		}
		later = mine
		_, err = q.Exec(ctx, `UPDATE payments_mpesatransaction SET fulfilled_at = now(), fulfil_error = '' WHERE id = $1`, id)
		return err
	})
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Error("fulfil", "payment", id, "err", err)
		}
		return
	}
	later.run(ctx)
}

type handler func(ctx context.Context, p *Payments, q pgx.Tx, t *Tx, later *after) error

var handlers map[string]handler

func init() { // in init: the handlers fulfil matched payments themselves
	handlers = map[string]handler{
		"subscriber":   fulfilSubscriber,
		"c2b":          fulfilPaybill,
		"isp_invoice":  fulfilInvoice,
		"platform_c2b": fulfilPlatformPaybill,
	}
}

// problem is a fulfilment failure worded for staff.
type problem string

func (p problem) Error() string { return string(p) }
