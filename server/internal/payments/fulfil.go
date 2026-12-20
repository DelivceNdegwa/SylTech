package payments

// What a payment buys (subscribers/services.py, subscribers/paybill.py, billing/services.py in Django).

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"syltech/internal/billing"
	"syltech/internal/messages"
)

// PyTime is a time as Python's isoformat wrote it into audit logs: "2026-12-19T10:00:00.123456+00:00".
func PyTime(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond()/1000 != 0 {
		return t.Format("2006-01-02T15:04:05.000000") + "+00:00"
	}
	return t.Format("2006-01-02T15:04:05") + "+00:00"
}

func audit(ctx context.Context, q pgx.Tx, action string, actor, isp *string, targetType, targetID, label string, payload map[string]any) error {
	_, err := q.Exec(ctx, `INSERT INTO audit_auditlog (action, actor_id, isp_id, target_type, target_id, target_label, payload, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now())`, action, actor, isp, targetType, targetID, cut(label, 120), payload)
	return err
}

func metaStr(m map[string]any, k string) string { return str(m[k]) }

// ---- a customer's package -------------------------------------------------------------------------------------

// addPeriod: when a purchase made at start runs out. Months are calendar months with the day clamped
// (31 January + 1 month = 28 or 29 February), counted in UTC as before.
func addPeriod(start time.Time, unit string, n int) time.Time {
	start = start.UTC()
	switch unit {
	case "minutes":
		return start.Add(time.Duration(n) * time.Minute)
	case "hours":
		return start.Add(time.Duration(n) * time.Hour)
	case "days":
		return start.AddDate(0, 0, n)
	}
	m := int(start.Month()) - 1 + n
	year, month := start.Year()+m/12, time.Month(m%12+1)
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	return time.Date(year, month, min(start.Day(), last), start.Hour(), start.Minute(), start.Second(), start.Nanosecond(), time.UTC)
}

type Package struct {
	ID, Name, Kind, Unit string
	Value                int
	Price                int64
}

func LoadPackage(ctx context.Context, q pgx.Tx, isp, id string) (*Package, error) {
	if !uuidLike(id) {
		return nil, nil
	}
	p := &Package{}
	var price string
	err := q.QueryRow(ctx, `SELECT id::text, name, kind, validity_unit, validity_value, price::text FROM packages_package
		WHERE id = $1 AND isp_id = $2`, id, isp).Scan(&p.ID, &p.Name, &p.Kind, &p.Unit, &p.Value, &price)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.Price, err = billing.Cents(price)
	return p, err
}

var kindName = map[string]string{"hotspot": "Hotspot", "pppoe": "PPPoE"}

// AssignPackage gives a customer a package. Time left on the same package carries on: the new period starts when
// it ends, so renewing early never loses days. The customer's routers are marked for a sync.
func AssignPackage(ctx context.Context, q pgx.Tx, sub string, p *Package, source string, price int64, payment *string) error {
	return AssignPackageBy(ctx, q, sub, p, source, price, payment, nil)
}

// AssignPackageBy is AssignPackage done by a staff member (recorded as who did it).
func AssignPackageBy(ctx context.Context, q pgx.Tx, sub string, p *Package, source string, price int64, payment, actor *string) error {
	var isp, kind, label string
	var current *string
	var expires *time.Time
	err := q.QueryRow(ctx, `SELECT isp_id::text, kind, package_id::text, expires_at,
			COALESCE(NULLIF(trim(full_name), ''), NULLIF(trim(username), ''), NULLIF(trim(email), ''), NULLIF(trim(phone), ''), COALESCE(mac_address, ''))
		FROM subscribers_subscriber WHERE id = $1 FOR UPDATE`, sub).Scan(&isp, &kind, &current, &expires, &label)
	if err != nil {
		return err
	}
	if p.Kind != kind {
		return problem("That's a " + kindName[p.Kind] + " package; this customer is " + kindName[kind] + ".")
	}
	now := time.Now()
	start := now
	if expires != nil && expires.After(now) && current != nil && *current == p.ID {
		start = *expires
	}
	end := addPeriod(start, p.Unit, p.Value)
	if _, err := q.Exec(ctx, `INSERT INTO subscribers_subscription (id, created_at, updated_at, package_name, price, starts_at,
			expires_at, source, created_by_id, isp_id, package_id, payment_id, subscriber_id)
		VALUES (gen_random_uuid(), now(), now(), $1, $2::numeric, $3, $4, $5, $10, $6, $7, $8, $9)`,
		p.Name, billing.Numeric(price), start, end, source, isp, p.ID, payment, sub, actor); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `UPDATE subscribers_subscriber SET package_id = $2, expires_at = $3, expired_handled_at = NULL,
		updated_at = now() WHERE id = $1`, sub, p.ID, end); err != nil {
		return err
	}
	if err := audit(ctx, q, "subscriber.package_assigned", actor, &isp, "Subscriber", sub, label,
		map[string]any{"package": p.Name, "source": source, "until": PyTime(end)}); err != nil {
		return err
	}
	return routersChanged(ctx, q, sub)
}

// routersChanged marks the routers carrying this customer out of date; syld's sync loop picks them up.
func routersChanged(ctx context.Context, q pgx.Tx, sub string) error {
	_, err := q.Exec(ctx, `UPDATE routers_router r SET packages_changed_at = now() FROM subscribers_subscriber s
		WHERE s.id = $1 AND r.isp_id = s.isp_id AND (
			(s.kind = 'pppoe' AND r.mode IN ('pppoe', 'both'))
			OR (s.kind <> 'pppoe' AND s.router_id IS NOT NULL AND r.id = s.router_id)
			OR (s.kind = 'hotspot' AND s.router_id IS NULL AND r.mode IN ('hotspot', 'both')))`, sub)
	return err
}

// textReceipt tells the customer their payment arrived (if the ISP texts its customers), after commit.
func (p *Payments) textReceipt(later *after, sub, txID string, amount int64, receipt *string) {
	later.add(func(ctx context.Context) {
		c, err := messages.ScanCustomer(p.DB.QueryRow(ctx, messages.CustomerSelect+`WHERE s.id = $1`, sub))
		if err != nil {
			return
		}
		r := ""
		if receipt != nil {
			r = *receipt
		}
		if err := messages.SendAction(ctx, p.DB, c, "payment_received", "pay:"+txID, kes(amount), r); err != nil {
			slog.Warn("payment receipt not sent", "payment", txID, "err", err)
		}
	})
}

// a customer bought a package (prompt or till payment)
func fulfilSubscriber(ctx context.Context, p *Payments, q pgx.Tx, t *Tx, later *after) error {
	sub, pkgID := metaStr(t.Meta, "subscriber_id"), metaStr(t.Meta, "package_id")
	gone := problem("Paid, but the customer or package no longer exists. Assign it manually.")
	if t.ISP == nil || !uuidLike(sub) {
		return gone
	}
	var exists bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM subscribers_subscriber WHERE id = $1 AND isp_id = $2)`, sub, *t.ISP).Scan(&exists); err != nil {
		return err
	}
	pk, err := LoadPackage(ctx, q, *t.ISP, pkgID)
	if err != nil {
		return err
	}
	if !exists || pk == nil {
		return gone
	}
	var done bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM subscribers_subscription WHERE payment_id = $1)`, t.ID).Scan(&done); err != nil || done {
		return err
	}
	if err := AssignPackage(ctx, q, sub, pk, "payment", t.Amount, &t.ID); err != nil {
		return err
	}
	p.textReceipt(later, sub, t.ID, t.Amount, t.Receipt)
	return nil
}

// ---- money paid straight to a till or paybill -------------------------------------------------------------

// PlainAccount: what someone typed as the account, compared loosely ("syl-2026-11 0042" == "SYL2026110042").
func PlainAccount(v string) string {
	var b strings.Builder
	for _, c := range strings.ToUpper(v) {
		if unicode.IsLetter(c) || unicode.IsDigit(c) {
			b.WriteRune(c)
		}
	}
	return b.String()
}

const testAccount = "SYLTECHTEST" // the "test till/paybill payments" check: recorded, never credited

// matchDirect: is a customer waiting for this till/paybill payment? Matched by the account code they were given,
// else the phone they said they'd pay from, else (when Safaricom hides the number) the only waiting payment of
// that amount. Enough money is required.
func (p *Payments) matchDirect(ctx context.Context, q pgx.Tx, c2b *Tx, later *after) (*Tx, error) {
	rows, err := q.Query(ctx, `SELECT `+txCols+` FROM payments_mpesatransaction
		WHERE status = 'awaiting' AND isp_id IS NOT DISTINCT FROM $1::uuid AND created_at >= $2
			AND COALESCE(charged_amount, amount) <= $3::numeric
		ORDER BY created_at FOR UPDATE`, c2b.ISP, time.Now().Add(-directWindow), billing.Numeric(c2b.Amount))
	if err != nil {
		return nil, err
	}
	var waiting []*Tx
	for rows.Next() {
		t, err := scanTx(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		waiting = append(waiting, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var match *Tx
	if account := PlainAccount(metaStr(c2b.Meta, "account")); account != "" {
		for _, t := range waiting {
			if metaStr(t.Meta, "account_code") == account {
				match = t
				break
			}
		}
	}
	if match == nil && c2b.Phone != "" {
		for _, t := range waiting {
			if t.Phone == c2b.Phone {
				match = t
				break
			}
		}
	}
	if match == nil && c2b.Phone == "" {
		var same []*Tx
		for _, t := range waiting {
			if t.Charge == c2b.Amount {
				same = append(same, t)
			}
		}
		if len(same) == 1 {
			match = same[0]
		}
	}
	if match == nil {
		return nil, nil
	}
	// One payment, one row that counts: the waiting payment takes the receipt (unique, so a Safaricom retry is
	// still recognised) and the incoming record steps aside as "merged".
	if _, err := q.Exec(ctx, `UPDATE payments_mpesatransaction SET receipt = NULL, status = 'merged' WHERE id = $1`, c2b.ID); err != nil {
		return nil, err
	}
	match.Meta["paid_by"], match.Meta["payer"], match.Meta["paid_amount"] = c2b.ID, metaStr(c2b.Meta, "payer"), billing.Numeric(c2b.Amount)
	if _, err := q.Exec(ctx, `UPDATE payments_mpesatransaction SET status = 'paid', result_code = '0', receipt = $2,
		paid_at = now(), meta = $3 WHERE id = $1`, match.ID, c2b.Receipt, match.Meta); err != nil {
		return nil, err
	}
	id := match.ID
	later.add(func(ctx context.Context) { p.Fulfil(ctx, id) })
	return match, nil
}

var spaces = regexp.MustCompile(`\s+`)

// NormalizePhone: 0712345678 / +254712345678 / 254112345678 -> 2547.../2541...; "" if it isn't one.
func NormalizePhone(raw string) string {
	s := strings.NewReplacer(" ", "", "\t", "", "\n", "", "-", "").Replace(raw)
	s = strings.TrimPrefix(s, "+")
	switch {
	case strings.HasPrefix(s, "254"):
		s = s[3:]
	case strings.HasPrefix(s, "0"):
		s = s[1:]
	}
	if len(s) != 9 || (s[0] != '7' && s[0] != '1') {
		return ""
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return ""
		}
	}
	return "254" + s
}

// findCustomer: the customer an account number points at: PPPoE username or hotspot login code first, then the
// phone on their account (only when that phone means one person).
func findCustomer(ctx context.Context, q pgx.Tx, isp, account string) (string, error) {
	acc := strings.ToLower(spaces.ReplaceAllString(account, ""))
	if acc == "" {
		return "", nil
	}
	var id string
	err := q.QueryRow(ctx, `SELECT id::text FROM subscribers_subscriber WHERE isp_id = $1 AND upper(username) = upper($2)
		ORDER BY kind DESC LIMIT 1`, isp, acc).Scan(&id)
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return id, err
	}
	phone := NormalizePhone(acc)
	if phone == "" {
		return "", nil
	}
	rows, err := q.Query(ctx, `SELECT id::text, kind FROM subscribers_subscriber WHERE isp_id = $1 AND phone = $2
		ORDER BY kind, created_at DESC LIMIT 2`, isp, phone)
	if err != nil {
		return "", err
	}
	var ids, kinds []string
	for rows.Next() {
		var i, k string
		if err := rows.Scan(&i, &k); err != nil {
			rows.Close()
			return "", err
		}
		ids, kinds = append(ids, i), append(kinds, k)
	}
	rows.Close()
	if len(ids) == 1 || (len(ids) == 2 && kinds[0] == "pppoe" && kinds[1] != "pppoe") {
		return ids[0], rows.Err()
	}
	return "", rows.Err()
}

const maxPeriods = 12 // a year in advance at most from one payment; the rest stays as credit

// credit adds a payment to the customer's credit, then renews their package as many times as it covers.
func (p *Payments) credit(ctx context.Context, q pgx.Tx, t *Tx, sub string, later *after, actor *string) (int, error) {
	var creditText string
	var pkgID *string
	if err := q.QueryRow(ctx, `SELECT credit::text, package_id::text FROM subscribers_subscriber WHERE id = $1 FOR UPDATE`, sub).
		Scan(&creditText, &pkgID); err != nil {
		return 0, err
	}
	balance, err := billing.Cents(creditText)
	if err != nil {
		return 0, err
	}
	balance += t.Amount
	renewed := 0
	if pkgID != nil {
		pk, err := LoadPackage(ctx, q, *t.ISP, *pkgID)
		if err != nil {
			return 0, err
		}
		for pk != nil && pk.Price > 0 && balance >= pk.Price && renewed < maxPeriods {
			if err := AssignPackageBy(ctx, q, sub, pk, "payment", pk.Price, &t.ID, actor); err != nil {
				return 0, err
			}
			balance -= pk.Price
			renewed++
		}
	}
	if _, err := q.Exec(ctx, `UPDATE subscribers_subscriber SET credit = $2::numeric WHERE id = $1`, sub, billing.Numeric(balance)); err != nil {
		return 0, err
	}
	if err := setMeta(ctx, q, t, map[string]any{"subscriber_id": sub, "renewed": renewed,
		"credit_after": billing.Numeric(balance), "needs_customer": false}); err != nil {
		return 0, err
	}
	p.textReceipt(later, sub, t.ID, t.Amount, t.Receipt)
	return renewed, nil
}

// a payment to an ISP's till or paybill
func fulfilPaybill(ctx context.Context, p *Payments, q pgx.Tx, t *Tx, later *after) error {
	if strings.ToUpper(strings.TrimSpace(metaStr(t.Meta, "account"))) == testAccount {
		return setMeta(ctx, q, t, map[string]any{"test": true})
	}
	matched, err := p.matchDirect(ctx, q, t, later)
	if err != nil {
		return err
	}
	if matched != nil {
		return setMeta(ctx, q, t, map[string]any{"for_payment": matched.ID})
	}
	sub, err := findCustomer(ctx, q, *t.ISP, metaStr(t.Meta, "account"))
	if err != nil {
		return err
	}
	if sub == "" { // nobody matches: it waits under Payments for the ISP to assign
		return setMeta(ctx, q, t, map[string]any{"needs_customer": true})
	}
	_, err = p.credit(ctx, q, t, sub, later, nil)
	return err
}

// ---- ISPs paying Syltech ------------------------------------------------------------------------------------

type invoice struct {
	ID, Number, ISP, Status string
	Amount, Paid            int64
	ISPPaid                 bool
}

func lockInvoice(ctx context.Context, q pgx.Tx, id string) (*invoice, error) {
	if !uuidLike(id) {
		return nil, nil
	}
	inv := &invoice{}
	var amount, paid string
	err := q.QueryRow(ctx, `SELECT v.id::text, v.number, v.isp_id::text, v.status, v.amount::text, v.amount_paid::text,
		i.paid_at IS NOT NULL FROM billing_invoice v JOIN tenancy_isp i ON i.id = v.isp_id WHERE v.id = $1 FOR UPDATE OF v`, id).
		Scan(&inv.ID, &inv.Number, &inv.ISP, &inv.Status, &amount, &paid, &inv.ISPPaid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if inv.Amount, err = billing.Cents(amount); err != nil {
		return nil, err
	}
	inv.Paid, err = billing.Cents(paid)
	return inv, err
}

// payable: open invoices, and for an ISP that has never paid, this month's invoice early (so an ended trial can be
// unlocked by paying).
func (inv *invoice) payable() bool {
	switch inv.Status {
	case "due", "partially_paid", "failed":
		return true
	}
	return inv.Status == "accruing" && !inv.ISPPaid
}

// recordPayment puts money on an invoice: the ledger entry, the new status, the end of a free trial, and a note
// to the ISP.
func (p *Payments) recordPayment(ctx context.Context, q pgx.Tx, inv *invoice, amount int64, method, reference string, tx *Tx, actor *string) error {
	return recordPayment(ctx, q, p.Site, inv, amount, method, reference, "", &tx.ID, actor, nil)
}

// Auditor writes an audit record the caller's way (a staff action: with their address); nil: as syld itself.
type Auditor func(q pgx.Tx, action string, isp *string, targetType, targetID, label string, payload map[string]any) error

// RecordInvoicePayment puts money on an invoice for Syltech staff (cash, a bank transfer, or a till payment they
// matched): locked, checked and written as an M-Pesa payment is. Refused (code invoice_not_open) when it isn't open.
func RecordInvoicePayment(ctx context.Context, q pgx.Tx, site, invoiceID string, amount int64, method, reference, reason string,
	payment, actor *string, rec Auditor) error {
	inv, err := lockInvoice(ctx, q, invoiceID)
	if err != nil {
		return err
	}
	if inv == nil {
		return &Refused{"not_found", "Invoice not found."}
	}
	if amount <= 0 {
		return &Refused{"validation_error", "Enter an amount above zero."}
	}
	if !inv.payable() {
		return &Refused{"invoice_not_open", "This invoice isn't open for payment."}
	}
	return recordPayment(ctx, q, site, inv, amount, method, reference, reason, payment, actor, rec)
}

func recordPayment(ctx context.Context, q pgx.Tx, site string, inv *invoice, amount int64, method, reference, reason string,
	payment, actor *string, rec Auditor) error {
	if amount <= 0 {
		return problem("Enter an amount above zero.")
	}
	if !inv.payable() {
		return problem("This invoice isn't open for payment.")
	}
	if _, err := q.Exec(ctx, `INSERT INTO billing_invoiceentry (kind, amount, method, reference, from_status, to_status, reason,
		at, actor_id, invoice_id, payment_id) VALUES ('payment', $1::numeric, $2, $3, '', '', $7, now(), $4, $5, $6)`,
		billing.Numeric(amount), method, cut(reference, 64), actor, inv.ID, payment, cut(reason, 255)); err != nil {
		return err
	}
	old := inv.Status
	inv.Paid += amount
	status := inv.Status
	paidNow := false
	if status != "reversed" && status != "accruing" {
		switch {
		case inv.Paid >= inv.Amount && inv.Amount > 0:
			status, paidNow = "paid", true
		case inv.Paid > 0:
			status = "partially_paid"
		case status == "paid" || status == "partially_paid":
			status = "due"
		}
	}
	if _, err := q.Exec(ctx, `UPDATE billing_invoice SET amount_paid = $2::numeric, status = $3, status_reason = '',
		paid_at = CASE WHEN $4 THEN COALESCE(paid_at, now()) ELSE paid_at END, updated_at = now() WHERE id = $1`,
		inv.ID, billing.Numeric(inv.Paid), status, paidNow); err != nil {
		return err
	}
	inv.Status = status
	if !inv.ISPPaid {
		if err := markPaid(ctx, q, inv.ISP, actor, "invoice "+inv.Number); err != nil {
			return err
		}
	}
	if rec == nil {
		rec = func(q pgx.Tx, action string, isp *string, targetType, targetID, label string, payload map[string]any) error {
			return audit(ctx, q, action, actor, isp, targetType, targetID, label, payload)
		}
	}
	if err := rec(q, "invoice.payment_recorded", &inv.ISP, "Invoice", inv.ID, inv.Number, map[string]any{
		"amount": billing.Numeric(amount), "method": method, "reference": reference, "from": old, "to": status}); err != nil {
		return err
	}
	body := "KES " + billing.Money(amount) + " received"
	if reference != "" {
		body += " (" + reference + ")"
	}
	if left := inv.Amount - inv.Paid; left <= 0 {
		body += ". The invoice is fully paid. Thank you."
	} else {
		body += ". KES " + billing.Money(left) + " still to pay."
	}
	return messages.Notify(ctx, q, site, messages.Notification{ISP: inv.ISP, Kind: "invoice_paid", Link: "/settings/billing",
		Title: "Payment received for invoice " + inv.Number, Body: body})
}

// markPaid: the ISP has paid Syltech. The trial no longer applies, and a trial lock is lifted.
func markPaid(ctx context.Context, q pgx.Tx, isp string, actor *string, reason string) error {
	var name, status string
	var paid bool
	var trialEnds *time.Time
	if err := q.QueryRow(ctx, `SELECT name, status, paid_at IS NOT NULL, trial_ends_at FROM tenancy_isp WHERE id = $1 FOR UPDATE`, isp).
		Scan(&name, &status, &paid, &trialEnds); err != nil || paid {
		return err
	}
	locked := trialEnds != nil && !trialEnds.After(time.Now())
	newStatus := status
	if locked && status == "expired" {
		newStatus = "active"
	}
	if _, err := q.Exec(ctx, `UPDATE tenancy_isp SET paid_at = now(), status = $2, updated_at = now() WHERE id = $1`, isp, newStatus); err != nil {
		return err
	}
	return audit(ctx, q, "isp.marked_paid", actor, &isp, "ISP", isp, name, map[string]any{"reason": reason, "unlocked": locked})
}

// an ISP paid an invoice by prompt, or at Syltech's till after saying it would
func fulfilInvoice(ctx context.Context, p *Payments, q pgx.Tx, t *Tx, _ *after) error {
	inv, err := lockInvoice(ctx, q, metaStr(t.Meta, "invoice_id"))
	if err != nil {
		return err
	}
	if inv == nil {
		return problem("Paid, but the invoice no longer exists. Record it manually.")
	}
	var done bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM billing_invoiceentry WHERE payment_id = $1)`, t.ID).Scan(&done); err != nil || done {
		return err
	}
	amount := t.Amount
	if c, ok := cents(t.Meta["paid_amount"]); ok && c > 0 { // paid at the till: what actually arrived
		amount = c
	}
	ref := ""
	if t.Receipt != nil {
		ref = *t.Receipt
	}
	return p.recordPayment(ctx, q, inv, amount, t.Gateway, ref, t, t.Initiator)
}

// money paid to Syltech's own till or paybill: a waiting "pay at the till" request first, then the invoice number
// typed as the account; anything else waits under Platform → Billing for staff to assign.
func fulfilPlatformPaybill(ctx context.Context, p *Payments, q pgx.Tx, t *Tx, later *after) error {
	account := PlainAccount(metaStr(t.Meta, "account"))
	if account == testAccount {
		return setMeta(ctx, q, t, map[string]any{"test": true})
	}
	matched, err := p.matchDirect(ctx, q, t, later)
	if err != nil {
		return err
	}
	if matched != nil {
		return setMeta(ctx, q, t, map[string]any{"for_payment": matched.ID})
	}
	var inv *invoice
	if account != "" {
		// account is letters and digits only (PlainAccount), so it can't carry LIKE wildcards
		rows, err := q.Query(ctx, `SELECT id::text, number FROM billing_invoice WHERE upper(number) LIKE '%' || $1`, account[max(0, len(account)-4):])
		if err != nil {
			return err
		}
		var id string
		for rows.Next() {
			var cid, number string
			if err := rows.Scan(&cid, &number); err != nil {
				rows.Close()
				return err
			}
			if id == "" && PlainAccount(number) == account {
				id = cid
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if id != "" {
			if inv, err = lockInvoice(ctx, q, id); err != nil {
				return err
			}
		}
	}
	if inv == nil || !inv.payable() {
		return setMeta(ctx, q, t, map[string]any{"needs_invoice": true})
	}
	var done bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM billing_invoiceentry WHERE payment_id = $1)`, t.ID).Scan(&done); err != nil {
		return err
	}
	if done {
		return problem("This payment is already on an invoice.")
	}
	ref := ""
	if t.Receipt != nil {
		ref = *t.Receipt
	}
	if err := p.recordPayment(ctx, q, inv, t.Amount, "mpesa", ref, t, nil); err != nil {
		return err
	}
	return setMeta(ctx, q, t, map[string]any{"needs_invoice": nil, "invoice_id": inv.ID, "isp_id": inv.ISP})
}

// invoicePaymentFailed notes a failed prompt on the invoice (not for "I'll pay at the till" that never came).
func invoicePaymentFailed(ctx context.Context, q pgx.Tx, t *Tx) error {
	if direct, _ := t.Meta["direct"].(bool); direct {
		return nil
	}
	inv, err := lockInvoice(ctx, q, metaStr(t.Meta, "invoice_id"))
	if err != nil || inv == nil {
		return err
	}
	if _, err := q.Exec(ctx, `INSERT INTO billing_invoiceentry (kind, amount, method, reference, from_status, to_status, reason,
		at, actor_id, invoice_id, payment_id) VALUES ('payment_failed', $1::numeric, $2, '', '', '', $3, now(), $4, $5, NULL)`,
		billing.Numeric(t.Amount), t.Gateway, cut(t.FailureReason, 255), t.Initiator, inv.ID); err != nil {
		return err
	}
	if inv.Status == "due" || inv.Status == "failed" { // partly paid stays partly paid
		_, err = q.Exec(ctx, `UPDATE billing_invoice SET status = 'failed', status_reason = $2, updated_at = now() WHERE id = $1`,
			inv.ID, cut(t.FailureReason, 255))
	}
	return err
}

func uuidLike(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
		} else if !unicode.Is(unicode.ASCII_Hex_Digit, c) {
			return false
		}
	}
	return true
}
