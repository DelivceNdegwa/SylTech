package api

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"syltech/internal/billing"
	"syltech/internal/messages"
	"syltech/internal/payments"
)

// What ISPs owe Syltech: their invoices and paying them (Settings → Billing), and Platform → Billing (receivables,
// a status set by hand, payments recorded or reversed, and till/paybill money that matched no invoice).
// The monthly invoice itself (opening, pricing, closing) is internal/billing; the ledger is billing_invoiceentry.

func (s *Server) billingRoutes() {
	s.handle("GET /isp/billing", ispAuth, s.myBilling)
	s.handle("GET /isp/billing/invoices/{id}", ispAuth, s.myInvoice)
	s.handle("POST /isp/billing/invoices/{id}/pay", ispAuth, s.payInvoice)
	s.handle("POST /isp/billing/invoices/{id}/pay-direct", ispAuth, s.payInvoiceDirect)
	s.handle("GET /isp/billing/payments/{id}", ispAuth, s.myInvoicePayment)

	s.handle("GET /platform/billing/invoices", platAuth, s.receivables)
	s.handle("GET /platform/billing/invoices/{id}", platAuth, s.platformInvoice)
	s.handle("POST /platform/billing/invoices/{id}/status", platAuth, s.invoiceStatus)
	s.handle("POST /platform/billing/invoices/{id}/payments", platAuth, s.manualPayment)
	s.handle("POST /platform/billing/entries/{id}/reverse", platAuth, s.reversePayment)
	s.handle("POST /platform/billing/roll", platAuth, s.rollInvoices)
	s.handle("GET /platform/billing/unmatched", platAuth, s.unmatchedPaybill)
	s.handle("POST /platform/billing/unmatched/{id}/assign", platAuth, s.assignPaybill)
}

// ---- an invoice, as both sides read it ------------------------------------------------------------------------

type invoiceISP struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type invoiceOut struct {
	ID           string     `json:"id"`
	Number       string     `json:"number"`
	ISP          invoiceISP `json:"isp"`
	PeriodStart  string     `json:"period_start"`
	PeriodEnd    string     `json:"period_end"`
	DueDate      string     `json:"due_date"`
	Status       string     `json:"status"`
	StatusReason string     `json:"status_reason"`
	Overdue      bool       `json:"overdue"`
	PppoeCount   int        `json:"pppoe_count"`
	PppoeFee     string     `json:"pppoe_fee"`
	PppoeBand    string     `json:"pppoe_band"`
	HotspotCount int        `json:"hotspot_count"`
	HotspotFee   string     `json:"hotspot_fee"`
	HotspotBand  string     `json:"hotspot_band"`
	SmsUnits     int        `json:"sms_units"`
	SmsRate      string     `json:"sms_rate"`
	SmsFee       string     `json:"sms_fee"`
	StaffCount   int        `json:"staff_count"`
	StaffRate    string     `json:"staff_rate"`
	StaffFee     string     `json:"staff_fee"`
	Amount       string     `json:"amount"`
	AmountPaid   string     `json:"amount_paid"`
	Balance      string     `json:"balance"`
	Currency     string     `json:"currency"`
	PaidAt       *Time      `json:"paid_at"`
	payable      bool       // open, or (an ISP that never paid) this month's early
	balanceCents int64
}

type entryOut struct {
	ID         int64  `json:"id"`
	Kind       string `json:"kind"`
	Amount     string `json:"amount"`
	Method     string `json:"method"`
	Reference  string `json:"reference"`
	FromStatus string `json:"from_status"`
	ToStatus   string `json:"to_status"`
	Reason     string `json:"reason"`
	Actor      string `json:"actor"`
	At         Time   `json:"at"`
	Reversible bool   `json:"reversible"`
}

type invoiceDetail struct {
	invoiceOut
	Entries []entryOut `json:"entries"`
}

// Overdue: still open after the due date (Nairobi's today). Payable: open, or the never-paid ISP's month so far.
const invoiceCols = `v.id::text, v.number, v.isp_id::text, i.name, to_char(v.period_start, 'YYYY-MM-DD'), to_char(v.period_end, 'YYYY-MM-DD'),
	to_char(v.due_date, 'YYYY-MM-DD'), v.status, v.status_reason,
	v.status IN ('due', 'partially_paid', 'failed') AND v.due_date < (now() AT TIME ZONE 'Africa/Nairobi')::date,
	v.pppoe_count, v.pppoe_fee::text, v.pppoe_band, v.hotspot_count, v.hotspot_fee::text, v.hotspot_band,
	v.sms_units, v.sms_rate::text, v.sms_fee::text, v.staff_count, v.staff_rate::text, v.staff_fee::text,
	v.amount::text, v.amount_paid::text, greatest(v.amount - v.amount_paid, 0)::text, v.currency, v.paid_at,
	v.status IN ('due', 'partially_paid', 'failed') OR (v.status = 'accruing' AND i.paid_at IS NULL)`

func scanInvoice(row pgx.Row) (*invoiceOut, error) {
	v := &invoiceOut{}
	var paid *time.Time
	if err := row.Scan(&v.ID, &v.Number, &v.ISP.ID, &v.ISP.Name, &v.PeriodStart, &v.PeriodEnd, &v.DueDate, &v.Status, &v.StatusReason,
		&v.Overdue, &v.PppoeCount, &v.PppoeFee, &v.PppoeBand, &v.HotspotCount, &v.HotspotFee, &v.HotspotBand, &v.SmsUnits, &v.SmsRate,
		&v.SmsFee, &v.StaffCount, &v.StaffRate, &v.StaffFee, &v.Amount, &v.AmountPaid, &v.Balance, &v.Currency, &paid, &v.payable); err != nil {
		return nil, err
	}
	v.PaidAt = timePtr(paid)
	c, err := billing.Cents(v.Balance)
	v.balanceCents = c
	return v, err
}

func (s *Server) invoices(ctx context.Context, q string, args ...any) ([]invoiceOut, error) {
	rows, err := s.DB.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []invoiceOut{}
	for rows.Next() {
		v, err := scanInvoice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

// invoice: one invoice (an ISP's own when isp is given); nil when there's none.
func (s *Server) invoice(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id string, isp *string) (*invoiceOut, error) {
	if !isUUID(id) {
		return nil, nil
	}
	v, err := scanInvoice(q.QueryRow(ctx, `SELECT `+invoiceCols+` FROM billing_invoice v JOIN tenancy_isp i ON i.id = v.isp_id
		WHERE v.id = $1 AND ($2::uuid IS NULL OR v.isp_id = $2)`, id, isp))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return v, err
}

// detail: the invoice with its ledger (latest 100); a payment is reversible until it has been reversed.
func (s *Server) invoiceDetail(ctx context.Context, id string, isp *string) (*invoiceDetail, error) {
	v, err := s.invoice(ctx, s.DB, id, isp)
	if err != nil || v == nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT e.id, e.kind, e.amount::text, e.method, e.reference, e.from_status, e.to_status, e.reason,
			COALESCE(NULLIF(u.full_name, ''), u.email, 'Syltech'), e.at,
			e.kind = 'payment' AND NOT EXISTS (SELECT 1 FROM billing_invoiceentry x WHERE x.invoice_id = e.invoice_id
				AND x.kind = 'reversal' AND x.reference = 'entry:' || e.id)
		FROM billing_invoiceentry e LEFT JOIN accounts_user u ON u.id = e.actor_id
		WHERE e.invoice_id = $1 ORDER BY e.at DESC, e.id DESC LIMIT 100`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	d := &invoiceDetail{invoiceOut: *v, Entries: []entryOut{}}
	for rows.Next() {
		var e entryOut
		var at time.Time
		if err := rows.Scan(&e.ID, &e.Kind, &e.Amount, &e.Method, &e.Reference, &e.FromStatus, &e.ToStatus, &e.Reason, &e.Actor, &at,
			&e.Reversible); err != nil {
			return nil, err
		}
		e.At = Time(at)
		d.Entries = append(d.Entries, e)
	}
	return d, rows.Err()
}

func noInvoice() *Error { return notFound("Invoice not found.") }

// ---- the ISP: what it owes Syltech ---------------------------------------------------------------------------

func (s *Server) myBilling(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	id, err := billing.Current(ctx, s.DB, t.ISP.ID)
	if err != nil {
		return 0, nil, err
	}
	current, err := s.invoice(ctx, s.DB, id, &t.ISP.ID)
	if err != nil {
		return 0, nil, err
	}
	past, err := s.invoices(ctx, `SELECT `+invoiceCols+` FROM billing_invoice v JOIN tenancy_isp i ON i.id = v.isp_id
		WHERE v.isp_id = $1 AND v.id <> $2 ORDER BY v.period_start DESC LIMIT 24`, t.ISP.ID, id)
	if err != nil {
		return 0, nil, err
	}
	var outstanding string
	if err := s.DB.QueryRow(ctx, `SELECT COALESCE(sum(amount - amount_paid), 0)::numeric(14, 2)::text FROM billing_invoice
		WHERE isp_id = $1 AND status IN ('due', 'partially_paid', 'failed')`, t.ISP.ID).Scan(&outstanding); err != nil {
		return 0, nil, err
	}
	setup, err := payments.ConfigOf(ctx, s.DB, nil) // Syltech's own till/paybill and prompts
	if err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"current": current, "invoices": past, "outstanding": outstanding, "ways": setup.Ways()}, nil
}

func (s *Server) myInvoice(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.invoice_id", "Input should be a valid UUID")
	}
	d, err := s.invoiceDetail(r.Context(), id, &t.ISP.ID)
	if err != nil {
		return 0, nil, err
	}
	if d == nil {
		return 0, nil, noInvoice()
	}
	return 200, d, nil
}

type payIn struct {
	Phone *string `json:"phone"`
}

// check: a Safaricom number, kept as 2547XXXXXXXX.
func (p *payIn) check() (string, error) {
	if p.Phone == nil {
		return "", invalid("phone", "Field required")
	}
	if len([]rune(*p.Phone)) > 20 {
		return "", invalid("phone", "String should have at most 20 characters")
	}
	phone := payments.NormalizePhone(*p.Phone)
	if phone == "" {
		return "", invalid("phone", "Enter a Safaricom number, e.g. 0712 345 678.")
	}
	return phone, nil
}

// payable: the invoice to pay, after the checks both ways of paying share (who may, how often, and what's owed).
func (s *Server) payable(r *Request) (*Tenant, *invoiceOut, string, error) {
	t, err := s.tenant(r, owner, admin, ispFinance)
	if err != nil {
		return nil, nil, "", err
	}
	id := r.PathValue("id")
	if !isUUID(id) {
		return nil, nil, "", invalid("path.invoice_id", "Input should be a valid UUID")
	}
	var in payIn
	if err := r.decode(&in); err != nil {
		return nil, nil, "", err
	}
	phone, err := in.check()
	if err != nil {
		return nil, nil, "", err
	}
	if err := r.limit("invoice-pay", t.ISP.ID, 10, 10*time.Minute); err != nil {
		return nil, nil, "", err
	}
	v, err := s.invoice(r.Context(), s.DB, id, &t.ISP.ID)
	if err != nil {
		return nil, nil, "", err
	}
	if v == nil {
		return nil, nil, "", noInvoice()
	}
	if !v.payable {
		return nil, nil, "", Fail(400, "invoice_not_open", "This invoice isn't open for payment.")
	}
	if v.balanceCents <= 0 {
		return nil, nil, "", Fail(400, "nothing_due", "Nothing is owed on this invoice.")
	}
	return t, v, phone, nil
}

func invoiceRef(number string) string {
	if n := len(number); n > 12 {
		return number[n-12:]
	}
	return number
}

func (s *Server) payInvoice(r *Request) (int, any, error) {
	t, v, phone, err := s.payable(r)
	if err != nil {
		return 0, nil, err
	}
	p, err := payments.RequestFor(r.Context(), s.DB, s.Cfg.Debug, nil, "isp_invoice", phone, v.balanceCents, invoiceRef(v.Number),
		map[string]any{"invoice_id": v.ID, "isp_id": t.ISP.ID}, &r.User.ID)
	if err != nil {
		return 0, nil, paymentError(err)
	}
	return 202, map[string]any{"id": p.ID, "status": "queued", "amount": p.Amount, "charged_amount": p.Charged, "test_mode": p.TestMode,
		"failure_reason": ""}, nil
}

// pay-direct: the ISP pays Syltech's till or paybill from the M-Pesa menu; the page shows where and how much, then
// waits for Safaricom's confirmation. A paybill's account is the invoice number without dashes.
func (s *Server) payInvoiceDirect(r *Request) (int, any, error) {
	t, v, phone, err := s.payable(r)
	if err != nil {
		return 0, nil, err
	}
	p, err := payments.DirectFor(r.Context(), s.DB, s.Cfg.Debug, nil, "isp_invoice", phone, v.balanceCents, invoiceRef(v.Number),
		payments.PlainAccount(v.Number), map[string]any{"invoice_id": v.ID, "isp_id": t.ISP.ID}, &r.User.ID)
	if err != nil {
		return 0, nil, paymentError(err)
	}
	return 202, map[string]any{"id": p.ID, "kind": p.Kind, "number": p.Number, "account": p.Account, "amount": p.Charged}, nil
}

func (s *Server) myInvoicePayment(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.tx_id", "Input should be a valid UUID")
	}
	var status, amount, reason string
	var charged *string
	var test bool
	err = s.DB.QueryRow(r.Context(), `SELECT status, amount::text, charged_amount::text, test_mode, failure_reason
		FROM payments_mpesatransaction WHERE id = $1 AND purpose = 'isp_invoice' AND meta->>'isp_id' = $2::text`, id, t.ISP.ID).
		Scan(&status, &amount, &charged, &test, &reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, notFound("Payment not found.")
	}
	if err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"id": id, "status": status, "amount": amount, "charged_amount": charged, "test_mode": test,
		"failure_reason": reason}, nil
}

// ---- the platform: receivables --------------------------------------------------------------------------------

var invoiceStatuses = set("accruing", "due", "partially_paid", "paid", "failed", "reversed")

func (s *Server) receivables(r *Request) (int, any, error) {
	status, err := r.queryChoice("status", "", invoiceStatuses)
	if err != nil {
		return 0, nil, err
	}
	q := r.URL.Query().Get("q")
	if len([]rune(q)) > 80 {
		return 0, nil, invalid("q", "String should have at most 80 characters")
	}
	page, err := r.queryInt("page", 1, 1, 1<<30)
	if err != nil {
		return 0, nil, err
	}
	size, err := r.queryInt("page_size", 50, 1, 100)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	now := time.Now().In(messages.Nairobi)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, messages.Nairobi)
	var out, overdue, accruing, collected string
	var overdueN, failedN int
	if err := s.DB.QueryRow(ctx, `SELECT
			COALESCE(sum(amount - amount_paid) FILTER (WHERE status IN ('due', 'partially_paid', 'failed')), 0)::numeric(14, 2)::text,
			COALESCE(sum(amount - amount_paid) FILTER (WHERE status IN ('due', 'partially_paid', 'failed')
				AND due_date < (now() AT TIME ZONE 'Africa/Nairobi')::date), 0)::numeric(14, 2)::text,
			count(*) FILTER (WHERE status IN ('due', 'partially_paid', 'failed') AND due_date < (now() AT TIME ZONE 'Africa/Nairobi')::date),
			COALESCE(sum(amount) FILTER (WHERE status = 'accruing'), 0)::numeric(14, 2)::text,
			count(*) FILTER (WHERE status = 'failed'),
			(SELECT (COALESCE(sum(amount) FILTER (WHERE kind = 'payment'), 0) - COALESCE(sum(amount) FILTER (WHERE kind = 'reversal'), 0))::numeric(14, 2)::text
				FROM billing_invoiceentry WHERE at >= $1)
		FROM billing_invoice`, month).Scan(&out, &overdue, &overdueN, &accruing, &failedN, &collected); err != nil {
		return 0, nil, err
	}
	var st, like *string
	if status != "" {
		st = &status
	}
	if q != "" {
		l := "%" + likeEscape(q) + "%"
		like = &l
	}
	const where = ` FROM billing_invoice v JOIN tenancy_isp i ON i.id = v.isp_id
		WHERE ($1::text IS NULL OR v.status = $1) AND (NOT $2 OR (v.status IN ('due', 'partially_paid', 'failed')
			AND v.due_date < (now() AT TIME ZONE 'Africa/Nairobi')::date))
			AND ($3::text IS NULL OR i.name ILIKE $3 OR v.number ILIKE $3)`
	var total int
	if err := s.DB.QueryRow(ctx, `SELECT count(*)`+where, st, r.queryBool("overdue"), like).Scan(&total); err != nil {
		return 0, nil, err
	}
	items, err := s.invoices(ctx, `SELECT `+invoiceCols+where+` ORDER BY v.period_start DESC, i.name, v.id LIMIT $4 OFFSET $5`,
		st, r.queryBool("overdue"), like, size, (page-1)*size)
	if err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"items": items, "total": total, "page": page, "page_size": size, "summary": map[string]any{
		"outstanding": out, "overdue": overdue, "overdue_count": overdueN, "accruing": accruing, "failed_count": failedN,
		"collected_this_month": collected}}, nil
}

func (s *Server) platformInvoice(r *Request) (int, any, error) {
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.invoice_id", "Input should be a valid UUID")
	}
	return s.showInvoice(r, id)
}

func (s *Server) showInvoice(r *Request, id string) (int, any, error) {
	d, err := s.invoiceDetail(r.Context(), id, nil)
	if err != nil {
		return 0, nil, err
	}
	if d == nil {
		return 0, nil, noInvoice()
	}
	return 200, d, nil
}

// auditor: what payments writes on staff's behalf, recorded as their own actions are (address, assisting).
func (s *Server) auditor(r *Request) payments.Auditor {
	return func(q pgx.Tx, action string, isp *string, targetType, targetID, label string, payload map[string]any) error {
		return s.auditIn(r, q, action, isp, targetType, targetID, label, payload)
	}
}

// reasonIn: a reason of 3–255 characters (and, as Django checks after, more than spaces).
func reasonIn(raw map[string]json.RawMessage, fields map[string]string) string {
	v, ok := raw["reason"]
	if !ok {
		fields["reason"] = "Field required"
		return ""
	}
	var reason string
	if json.Unmarshal(v, &reason) != nil {
		fields["reason"] = "Input should be a valid string"
		return ""
	}
	if e := required("reason", reason, 3, 255); e != nil {
		fields["reason"] = e.Details["fields"].(map[string]string)["reason"]
	}
	return reason
}

func choiceIn(raw map[string]json.RawMessage, field string, ok roles, labels []string, fields map[string]string) string {
	v, present := raw[field]
	if !present {
		fields[field] = "Field required"
		return ""
	}
	var c string
	if json.Unmarshal(v, &c) != nil || !ok[c] {
		fields[field] = "Input should be " + quoteList(labels)
		return ""
	}
	return c
}

func (s *Server) invoiceStatus(r *Request) (int, any, error) {
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.invoice_id", "Input should be a valid UUID")
	}
	var raw map[string]json.RawMessage
	if err := r.decode(&raw); err != nil {
		return 0, nil, err
	}
	fields := map[string]string{}
	status := choiceIn(raw, "status", invoiceStatuses, []string{"accruing", "due", "partially_paid", "paid", "failed", "reversed"}, fields)
	reason := reasonIn(raw, fields)
	if len(fields) > 0 {
		return 0, nil, fieldErrors(fields, "status", "reason")
	}
	ctx := r.Context()
	if v, err := s.invoice(ctx, s.DB, id, nil); err != nil || v == nil {
		if err == nil {
			err = noInvoice()
		}
		return 0, nil, err
	}
	if strings.TrimSpace(reason) == "" {
		return 0, nil, Fail(400, "validation_error", "Say why you're changing the status.").With(map[string]any{"field": "reason"})
	}
	if status == "accruing" {
		return 0, nil, Fail(400, "validation_error", "An invoice can't be set back to accruing.")
	}
	t, err := billing.LoadTariffs(ctx, s.DB)
	if err != nil {
		return 0, nil, err
	}
	reason = cut(reason, 255)
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var old, isp, number string
		if err := tx.QueryRow(ctx, `SELECT status, isp_id::text, number FROM billing_invoice WHERE id = $1 FOR UPDATE`, id).
			Scan(&old, &isp, &number); err != nil {
			return err
		}
		if old == "accruing" { // closed early: the amount is fixed from today's counts
			if _, err := billing.Price(ctx, tx, t, id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE billing_invoice SET status = $2::text, status_reason = $3,
				closed_at = CASE WHEN $4 THEN now() ELSE closed_at END,
				paid_at = CASE WHEN $2::text = 'paid' THEN COALESCE(paid_at, now()) ELSE paid_at END, updated_at = now()
			WHERE id = $1`, id, status, reason, old == "accruing"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO billing_invoiceentry (invoice_id, kind, amount, method, reference, from_status, to_status,
			reason, actor_id, at) VALUES ($1, 'status', 0, '', '', $2, $3, $4, $5, now())`, id, old, status, reason, r.User.ID); err != nil {
			return err
		}
		return s.auditIn(r, tx, "invoice.status_changed", &isp, "Invoice", id, number,
			map[string]any{"from": old, "to": status, "reason": reason})
	})
	if err != nil {
		return 0, nil, err
	}
	return s.showInvoice(r, id)
}

var entryMethods = set("mpesa", "kopokopo", "cash", "bank", "other")

func (s *Server) manualPayment(r *Request) (int, any, error) {
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.invoice_id", "Input should be a valid UUID")
	}
	var raw map[string]json.RawMessage
	if err := r.decode(&raw); err != nil {
		return 0, nil, err
	}
	fields := map[string]string{}
	var amount int64
	if v, ok := raw["amount"]; !ok {
		fields["amount"] = "Field required"
	} else if c, e := decimalIn("amount", v, 12, 2, 0); e != nil {
		fields["amount"] = e.Details["fields"].(map[string]string)["amount"]
	} else if c == nil || *c <= 0 {
		if c == nil {
			fields["amount"] = "Decimal input should be an integer or a valid decimal" // null
		} else {
			fields["amount"] = "Input should be greater than 0"
		}
	} else {
		amount = *c
	}
	method := choiceIn(raw, "method", entryMethods, []string{"mpesa", "kopokopo", "cash", "bank", "other"}, fields)
	text := func(k string, max int) string {
		v, ok := raw[k]
		if !ok {
			return ""
		}
		var x string
		if json.Unmarshal(v, &x) != nil {
			fields[k] = "Input should be a valid string"
		} else if len([]rune(x)) > max {
			fields[k] = "String should have at most " + strconv.Itoa(max) + " characters"
		}
		return x
	}
	reference, reason := text("reference", 64), text("reason", 255)
	if len(fields) > 0 {
		return 0, nil, fieldErrors(fields, "amount", "method", "reference", "reason")
	}
	if reason == "" {
		reason = "Recorded by Syltech staff"
	}
	ctx := r.Context()
	if v, err := s.invoice(ctx, s.DB, id, nil); err != nil || v == nil {
		if err == nil {
			err = noInvoice()
		}
		return 0, nil, err
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		return payments.RecordInvoicePayment(ctx, tx, s.Cfg.SiteURL, id, amount, method, reference, reason, nil, &r.User.ID, s.auditor(r))
	})
	if err != nil {
		return 0, nil, paymentError(err)
	}
	return s.showInvoice(r, id)
}

func (s *Server) reversePayment(r *Request) (int, any, error) {
	entry, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, nil, invalid("path.entry_id", "Input should be a valid integer, unable to parse string as an integer")
	}
	var raw map[string]json.RawMessage
	if err := r.decode(&raw); err != nil {
		return 0, nil, err
	}
	fields := map[string]string{}
	reason := reasonIn(raw, fields)
	if len(fields) > 0 {
		return 0, nil, fieldErrors(fields, "reason")
	}
	ctx := r.Context()
	var invoiceID string
	if err := s.DB.QueryRow(ctx, `SELECT invoice_id::text FROM billing_invoiceentry WHERE id = $1`, entry).Scan(&invoiceID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, notFound("Entry not found.")
		}
		return 0, nil, err
	}
	if strings.TrimSpace(reason) == "" {
		return 0, nil, Fail(400, "validation_error", "Say why the payment is being reversed.").With(map[string]any{"field": "reason"})
	}
	reason = cut(reason, 255)
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var old, isp, number, amountText, paidText string
		if err := tx.QueryRow(ctx, `SELECT status, isp_id::text, number, amount::text, amount_paid::text FROM billing_invoice
			WHERE id = $1 FOR UPDATE`, invoiceID).Scan(&old, &isp, &number, &amountText, &paidText); err != nil {
			return err
		}
		var kind, method, entryAmount string
		var reversed bool
		if err := tx.QueryRow(ctx, `SELECT e.kind, e.method, e.amount::text, EXISTS (SELECT 1 FROM billing_invoiceentry x
				WHERE x.invoice_id = e.invoice_id AND x.kind = 'reversal' AND x.reference = 'entry:' || e.id)
			FROM billing_invoiceentry e WHERE e.id = $1`, entry).Scan(&kind, &method, &entryAmount, &reversed); err != nil {
			return err
		}
		if kind != "payment" || reversed {
			return Fail(400, "not_reversible", "Only a payment can be reversed, once.")
		}
		amount, err1 := billing.Cents(amountText)
		paid, err2 := billing.Cents(paidText)
		back, err3 := billing.Cents(entryAmount)
		if err := errors.Join(err1, err2, err3); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO billing_invoiceentry (invoice_id, kind, amount, method, reference, from_status, to_status,
			reason, actor_id, at) VALUES ($1, 'reversal', $2::numeric, $3, $4, '', '', $5, $6, now())`,
			invoiceID, entryAmount, method, "entry:"+strconv.FormatInt(entry, 10), reason, r.User.ID); err != nil {
			return err
		}
		paid = max(0, paid-back)
		status, paidNow := settle(old, amount, paid)
		if _, err := tx.Exec(ctx, `UPDATE billing_invoice SET amount_paid = $2::numeric, status = $3,
				paid_at = CASE WHEN $4 THEN NULL WHEN $5 THEN COALESCE(paid_at, now()) ELSE paid_at END, updated_at = now()
			WHERE id = $1`, invoiceID, billing.Numeric(paid), status, paid < amount, paidNow); err != nil {
			return err
		}
		return s.auditIn(r, tx, "invoice.payment_reversed", &isp, "Invoice", invoiceID, number,
			map[string]any{"amount": entryAmount, "reason": reason, "from": old, "to": status})
	})
	if err != nil {
		return 0, nil, err
	}
	return s.showInvoice(r, invoiceID)
}

// settle: an invoice's status from what has been paid (accruing settles when the month closes; reversed stays).
func settle(status string, amount, paid int64) (string, bool) {
	switch {
	case status == "reversed" || status == "accruing":
		return status, false
	case paid >= amount && amount > 0:
		return "paid", true
	case paid > 0:
		return "partially_paid", false
	case status == "paid" || status == "partially_paid":
		return "due", false
	}
	return status, false
}

func (s *Server) rollInvoices(r *Request) (int, any, error) {
	opened, closed, err := (&billing.Invoices{DB: s.DB, Site: s.Cfg.SiteURL}).RollNow(r.Context())
	if err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"opened": opened, "closed": closed}, nil
}

// ---- till/paybill money that matched no invoice -------------------------------------------------------------------

// Paid to Syltech's till/paybill with a wrong account, or a till payment nobody said they'd make: staff choose the
// invoice; it's never dropped.
const unmatchedWhere = `isp_id IS NULL AND purpose = 'c2b' AND status = 'paid' AND meta @> '{"needs_invoice": true}'`

func (s *Server) unmatchedPaybill(r *Request) (int, any, error) {
	rows, err := s.DB.Query(r.Context(), `SELECT id::text, amount::text, receipt, COALESCE(meta->>'account', ''), COALESCE(meta->>'payer', ''),
		phone, created_at FROM payments_mpesatransaction WHERE `+unmatchedWhere+` ORDER BY created_at DESC LIMIT 100`)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, amount, account, payer, phone string
		var receipt *string
		var at time.Time
		if err := rows.Scan(&id, &amount, &receipt, &account, &payer, &phone, &at); err != nil {
			return 0, nil, err
		}
		out = append(out, map[string]any{"id": id, "amount": amount, "receipt": receipt, "account": account, "payer": payer,
			"phone": phone, "created_at": Time(at)})
	}
	return 200, out, rows.Err()
}

func (s *Server) assignPaybill(r *Request) (int, any, error) {
	txID := r.PathValue("id")
	if !isUUID(txID) {
		return 0, nil, invalid("path.tx_id", "Input should be a valid UUID")
	}
	var in struct {
		InvoiceID *string `json:"invoice_id"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if in.InvoiceID == nil {
		return 0, nil, invalid("invoice_id", "Field required")
	}
	if !isUUID(*in.InvoiceID) {
		return 0, nil, invalid("invoice_id", "Input should be a valid UUID")
	}
	id := *in.InvoiceID
	ctx := r.Context()
	var found bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM payments_mpesatransaction WHERE id = $1 AND `+unmatchedWhere+`)`, txID).
		Scan(&found); err != nil {
		return 0, nil, err
	}
	if !found {
		return 0, nil, notFound("Payment not found, or it's already on an invoice.")
	}
	v, err := s.invoice(ctx, s.DB, id, nil)
	if err != nil {
		return 0, nil, err
	}
	if v == nil {
		return 0, nil, noInvoice()
	}
	// one transaction: the payment is locked, put on the invoice and marked as matched together
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var amount, receipt string
		if err := tx.QueryRow(ctx, `SELECT amount::text, COALESCE(receipt, '') FROM payments_mpesatransaction
			WHERE id = $1 AND `+unmatchedWhere+` FOR UPDATE`, txID).Scan(&amount, &receipt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return notFound("Payment not found, or it's already on an invoice.")
			}
			return err
		}
		var done bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM billing_invoiceentry WHERE payment_id = $1)`, txID).Scan(&done); err != nil {
			return err
		}
		if done {
			return Fail(400, "already_assigned", "This payment is already on an invoice.")
		}
		c, err := billing.Cents(amount)
		if err != nil {
			return err
		}
		if err := payments.RecordInvoicePayment(ctx, tx, s.Cfg.SiteURL, id, c, "mpesa", receipt, "Matched by Syltech staff", &txID,
			&r.User.ID, s.auditor(r)); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE payments_mpesatransaction SET meta = (meta - 'needs_invoice')
			|| jsonb_build_object('invoice_id', $2::text, 'isp_id', $3::text) WHERE id = $1`, txID, id, v.ISP.ID)
		return err
	})
	if err != nil {
		return 0, nil, paymentError(err)
	}
	return s.showInvoice(r, id)
}
