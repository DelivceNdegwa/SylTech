package payments

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"syltech/internal/billing"
)

// Payment settings: checking keys with the provider, registering a till/paybill for menu payments, and the
// sandbox's pretend payment. A held server (the test server) never contacts a provider.

var errProviderHeld = fail("Payments are switched off on this test server: Syltech didn't contact the provider.", "held", false)

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// LoadConfig reads one gateway account of an owner (nil isp: Syltech's own) with its encrypted keys.
// nil when it isn't set up.
func LoadConfig(ctx context.Context, q querier, gateway string, isp *string) (*Config, error) {
	c := &Config{Gateway: gateway}
	var err error
	if gateway == "kopokopo" {
		err = q.QueryRow(ctx, `SELECT id::text, environment, till_number, secrets_version, client_id_enc, client_secret_enc,
			api_key_enc, isp_id::text FROM payments_kopokopoconfig WHERE isp_id IS NOT DISTINCT FROM $1::uuid`, isp).
			Scan(&c.ID, &c.Env, &c.Till, &c.Version, &c.enc[0], &c.enc[1], &c.enc[2], &c.ISP)
	} else {
		err = q.QueryRow(ctx, `SELECT id::text, environment, kind, shortcode, till_number, account_label, secrets_version,
			consumer_key_enc, consumer_secret_enc, passkey_enc, isp_id::text,
			COALESCE(NULLIF(c2b_shortcode, ''), CASE WHEN kind = 'till' THEN till_number ELSE shortcode END)
			FROM payments_mpesaconfig WHERE isp_id IS NOT DISTINCT FROM $1::uuid`, isp).
			Scan(&c.ID, &c.Env, &c.Kind, &c.Shortcode, &c.Till, &c.Label, &c.Version, &c.enc[0], &c.enc[1], &c.enc[2], &c.ISP, &c.Menu)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

// Check logs in to the provider afresh with the stored keys (an error says why it refused).
func (v *Vault) Check(ctx context.Context, c *Config, hold bool) error {
	if hold {
		return errProviderHeld
	}
	e, err := v.entry(ctx, c)
	if err != nil {
		return err
	}
	e.drop()
	if c.Gateway == "kopokopo" {
		_, _, err = v.k2Token(ctx, c)
	} else {
		_, _, err = v.darajaToken(ctx, c)
	}
	return err
}

var c2bBanned = []string{"mpesa", "m-pesa", "safaricom", "exe", "exec", "cmd", "sql", "query"}

func darajaOK(body map[string]any, fallback string) error {
	code := "0"
	if v, ok := body["ResponseCode"]; ok {
		code = str(v)
	}
	if code != "0" && code != "00000000" {
		why := str(body["ResponseDescription"])
		if why == "" {
			why = fallback
		}
		return fail(cut(why, 200), code, false)
	}
	return nil
}

// RegisterC2B tells Safaricom where to send payments made straight to the till or paybill. ResponseType
// "Completed": if Syltech can't be reached, Safaricom completes the payment anyway.
func (v *Vault) RegisterC2B(ctx context.Context, c *Config, hold bool, confirm, validate string) error {
	lowered := strings.ToLower(confirm + validate)
	for _, w := range c2bBanned {
		if strings.Contains(lowered, w) {
			return fail(`Safaricom refuses callback addresses containing "`+w+`". Change PUBLIC_BASE_URL.`, "c2b_url", false)
		}
	}
	if hold {
		return errProviderHeld
	}
	payload := map[string]any{"ShortCode": c.Menu, "ResponseType": "Completed", "ConfirmationURL": confirm, "ValidationURL": validate}
	// the sandbox documents v1 and often answers v2 with "Service is currently unreachable"; live uses v2
	paths := []string{"/mpesa/c2b/v1/registerurl", "/mpesa/c2b/v2/registerurl"}
	if c.Env != "sandbox" {
		paths[0], paths[1] = paths[1], paths[0]
	}
	var first *Error
	for _, p := range paths {
		body, err := v.darajaPost(ctx, c, p, payload)
		if err == nil {
			err = darajaOK(body, "Safaricom didn't accept the addresses.")
		}
		if err == nil {
			return nil
		}
		var e *Error
		if !errors.As(err, &e) {
			return err
		}
		if first == nil {
			first = e
		}
	}
	if c.Env == "sandbox" && c.Menu == "174379" {
		return fail(first.Message+" In the sandbox, till/paybill payments use the C2B test shortcode (600xxx on Daraja's C2B "+
			"simulator page), not 174379, which is for prompts only. Enter it as the menu payments number in the M-Pesa settings.",
			first.Code, false)
	}
	return first
}

// SimulateC2B (sandbox only): Safaricom sends a pretend menu payment to the confirmation address.
func (v *Vault) SimulateC2B(ctx context.Context, c *Config, hold bool, account string) error {
	if c.Env != "sandbox" {
		return fail("Simulated payments only exist in the sandbox. Pay a small amount from your phone instead.", "not_sandbox", false)
	}
	if hold {
		return errProviderHeld
	}
	till := c.Kind == "till"
	command, ref := "CustomerPayBillOnline", account
	if till {
		command, ref = "CustomerBuyGoodsOnline", ""
	}
	body, err := v.darajaPost(ctx, c, "/mpesa/c2b/v1/simulate", map[string]any{"ShortCode": c.Menu, "CommandID": command,
		"Amount": 1, "Msisdn": "254708374149", "BillRefNumber": ref})
	if err != nil {
		return err
	}
	return darajaOK(body, "Safaricom didn't accept the simulation.")
}

// PretendC2B (sandbox only): a pretend KES 1 menu payment sent through the same path Safaricom's takes
// (recorded, matched, never credited: the account is the test account).
func (p *Payments) PretendC2B(ctx context.Context, token, kind, menu string) error {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	typ := "Pay Bill"
	if kind == "till" {
		typ = "Buy Goods"
	}
	return p.C2B(ctx, token, map[string]any{"TransactionType": typ, "TransID": "SYLT" + strings.ToUpper(hex.EncodeToString(b)),
		"TransAmount": "1.00", "BusinessShortCode": menu, "BillRefNumber": testAccount, "MSISDN": "254708374149",
		"FirstName": "Sandbox", "LastName": "Test"})
}

// TestAccount: the account number of "Test till/paybill payments" (recorded, never credited).
const TestAccount = testAccount

// Assign: the ISP says whose a paybill payment is (its account number matched nobody). One transaction: the
// payment and the customer are locked, the credit and renewals, the audit record; the receipt text after.
func (p *Payments) Assign(ctx context.Context, isp, txID, sub string, actor *string, rec Auditor) error {
	later := after{}
	err := pgx.BeginFunc(ctx, p.DB, func(q pgx.Tx) error {
		t, err := lockTx(ctx, q, txID)
		if err != nil {
			return err
		}
		if needs, _ := t.Meta["needs_customer"].(bool); !needs {
			return &Refused{"already_assigned", "This payment already belongs to a customer."}
		}
		n, err := p.credit(ctx, q, t, sub, &later, actor)
		if err != nil {
			return err
		}
		var label string
		if err := q.QueryRow(ctx, `SELECT COALESCE(NULLIF(full_name, ''), NULLIF(username, ''), NULLIF(email, ''), NULLIF(phone, ''),
				COALESCE(mac_address, '')) FROM subscribers_subscriber WHERE id = $1`, sub).Scan(&label); err != nil {
			return err
		}
		var receipt any
		if t.Receipt != nil {
			receipt = *t.Receipt
		}
		return rec(q, "payments.paybill_assigned", &isp, "Subscriber", sub, label,
			map[string]any{"receipt": receipt, "amount": billing.Numeric(t.Amount), "renewed": n})
	})
	if err != nil {
		return err
	}
	later.run(ctx)
	return nil
}
