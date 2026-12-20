// Package billing is what ISPs pay Syltech (apps/billing, apps/tenancy tariff and trials): the monthly invoice,
// opened at the start of a month, re-priced from live counts while it accrues and fixed when the month ends; and
// the free trial, with a heads-up before it ends and the lock when it has.
//
// Money: every amount in these tables has two decimal places and is only ever multiplied by a whole count, so
// whole cents (int64) give exactly the results Python's Decimal does. Amounts are read and written as numeric
// text; nothing passes through a float.
package billing

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/base"
	"syltech/internal/messages"
)

const dueAfterDays = 7 // due a week after the month ends

// Cents parses a numeric value like "1234.5" or "-3.25" into cents.
func Cents(s string) (int64, error) {
	s = strings.TrimSpace(s)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	whole, frac, _ := strings.Cut(s, ".")
	if len(frac) > 2 {
		if strings.Trim(frac[2:], "0") != "" {
			return 0, fmt.Errorf("%q has more than two decimal places", s)
		}
		frac = frac[:2]
	}
	frac += strings.Repeat("0", 2-len(frac))
	if whole == "" {
		whole = "0"
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, err
	}
	f, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, err
	}
	c := w*100 + f
	if neg {
		c = -c
	}
	return c, nil
}

// Numeric writes cents as numeric text ("1234.50").
func Numeric(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	return fmt.Sprintf("%s%d.%02d", sign, c/100, c%100)
}

// Money is how an amount reads in messages: "1,234.50".
func Money(c int64) string {
	s := Numeric(c)
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	whole, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return sign + b.String() + "." + frac
}

// Band is one row of a tariff: up to UpTo customers (nil = and above), a flat fee plus a fee per customer.
type Band struct {
	Start       int
	UpTo        *int
	Fee, PerSub int64
	Currency    string
}

// Label: "1–50", "51+".
func (b *Band) Label() string {
	if b == nil {
		return ""
	}
	if b.UpTo == nil {
		return fmt.Sprintf("%d+", max(1, b.Start))
	}
	return fmt.Sprintf("%d–%d", max(1, b.Start), *b.UpTo)
}

// BandFor is the band a count falls in; above the last band, the last band (an ISP always has a price).
func BandFor(n int, table []Band) *Band {
	for i := range table {
		if table[i].UpTo == nil || n <= *table[i].UpTo {
			return &table[i]
		}
	}
	if len(table) == 0 {
		return nil
	}
	return &table[len(table)-1]
}

// Tariffs are both tables of bands, in order.
type Tariffs map[string][]Band

func LoadTariffs(ctx context.Context, db *pgxpool.Pool) (Tariffs, error) {
	rows, err := db.Query(ctx, `SELECT kind, up_to, monthly_fee::text, per_subscriber::text, currency FROM tenancy_tariffband
		ORDER BY kind, up_to ASC NULLS LAST`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := Tariffs{"pppoe": nil, "hotspot": nil}
	start := map[string]int{}
	for rows.Next() {
		var kind, fee, per, cur string
		var upTo *int
		if err := rows.Scan(&kind, &upTo, &fee, &per, &cur); err != nil {
			return nil, err
		}
		b := Band{Start: start[kind], UpTo: upTo, Currency: cur}
		if b.Fee, err = Cents(fee); err != nil {
			return nil, err
		}
		if b.PerSub, err = Cents(per); err != nil {
			return nil, err
		}
		out[kind] = append(out[kind], b)
		start[kind] = 1
		if upTo != nil {
			start[kind] = *upTo + 1
		}
	}
	return out, rows.Err()
}

// Line is one customer type on the bill.
type Line struct {
	Count int
	Band  *Band
	Fee   int64
}

// Bill prices both customer types. A type with no customers costs nothing (an ISP selling only hotspot pays
// no PPPoE base fee).
func Bill(counts map[string]int, t Tariffs) (pppoe, hotspot Line, total int64, currency string) {
	currency = "KES"
	line := func(kind string) Line {
		n := counts[kind]
		l := Line{Count: n}
		if n > 0 {
			if l.Band = BandFor(n, t[kind]); l.Band != nil {
				l.Fee = l.Band.Fee + l.Band.PerSub*int64(n)
				currency = l.Band.Currency
			}
		}
		return l
	}
	pppoe, hotspot = line("pppoe"), line("hotspot")
	return pppoe, hotspot, pppoe.Fee + hotspot.Fee, currency
}

// localDay is midnight in Nairobi on a date.
func localDay(d time.Time) time.Time {
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, messages.Nairobi)
}

// price re-prices an invoice from the live counts (inside tx, the row already locked or just made).
func price(ctx context.Context, tx pgx.Tx, t Tariffs, id string) (amount int64, err error) {
	var isp string
	var start, end time.Time
	var team bool
	if err := tx.QueryRow(ctx, `SELECT i.isp_id::text, i.period_start, i.period_end, COALESCE((p.addons->>'team')::boolean, false)
		FROM billing_invoice i JOIN tenancy_isp p ON p.id = i.isp_id WHERE i.id = $1`, id).Scan(&isp, &start, &end, &team); err != nil {
		return 0, err
	}
	// Active customers, the client's definition: PPPoE not expired and not disabled; hotspot: a device that
	// bought something in the last 30 days.
	counts := map[string]int{}
	rows, err := tx.Query(ctx, `SELECT s.kind, count(*) FROM subscribers_subscriber s WHERE s.isp_id = $1 AND (
			(s.kind = 'pppoe' AND s.expires_at > now() AND NOT s.is_disabled)
			OR (s.kind = 'hotspot' AND EXISTS (SELECT 1 FROM subscribers_subscription u WHERE u.subscriber_id = s.id
				AND u.starts_at >= now() - interval '30 days'))) GROUP BY s.kind`, isp)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			rows.Close()
			return 0, err
		}
		counts[k] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	pppoe, hotspot, fee, currency := Bill(counts, t)

	// SMS parts sent through Syltech this month (customer messages and broadcasts; alerts and tests are free).
	var units int64
	var smsRate, staffRate string
	var staff int64
	if err := tx.QueryRow(ctx, `SELECT
			(SELECT COALESCE(sum(units), 0) FROM sms_message WHERE isp_id = $1 AND status = 'sent' AND sent_at >= $2 AND sent_at < $3
				AND purpose IN ('action', 'broadcast')),
			COALESCE((SELECT fee_per_unit::text FROM sms_pricing WHERE id = 1), '0'),
			CASE WHEN $4 THEN (SELECT count(*) FROM tenancy_membership WHERE isp_id = $1 AND is_active AND role <> 'owner') ELSE 0 END,
			CASE WHEN $4 THEN COALESCE((SELECT staff_monthly_fee::text FROM billing_addonpricing WHERE id = 1), '0') ELSE '0' END`,
		isp, localDay(start), localDay(end).AddDate(0, 0, 1), team).Scan(&units, &smsRate, &staff, &staffRate); err != nil {
		return 0, err
	}
	smsCents, err := Cents(smsRate)
	if err != nil {
		return 0, err
	}
	staffCents, err := Cents(staffRate)
	if err != nil {
		return 0, err
	}
	smsFee, staffFee := smsCents*units, staffCents*staff
	amount = fee + smsFee + staffFee
	_, err = tx.Exec(ctx, `UPDATE billing_invoice SET pppoe_count = $2, pppoe_fee = $3::numeric, pppoe_band = $4,
			hotspot_count = $5, hotspot_fee = $6::numeric, hotspot_band = $7, sms_units = $8, sms_rate = $9::numeric, sms_fee = $10::numeric,
			staff_count = $11, staff_rate = $12::numeric, staff_fee = $13::numeric, amount = $14::numeric, currency = $15, updated_at = now()
		WHERE id = $1`, id, pppoe.Count, Numeric(pppoe.Fee), pppoe.Band.Label(), hotspot.Count, Numeric(hotspot.Fee), hotspot.Band.Label(),
		units, Numeric(smsCents), Numeric(smsFee), staff, Numeric(staffCents), Numeric(staffFee), Numeric(amount), currency)
	return amount, err
}

// open makes this month's invoice for an ISP (numbers are sequential per month: retried on a clash).
func open(ctx context.Context, db *pgxpool.Pool, t Tariffs, isp string, today time.Time) error {
	start := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, -1)
	for range 3 {
		done := false
		err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			var id string
			err := tx.QueryRow(ctx, `INSERT INTO billing_invoice (id, number, isp_id, period_start, period_end, due_date, status,
					status_reason, pppoe_count, pppoe_fee, pppoe_band, hotspot_count, hotspot_fee, hotspot_band, amount, amount_paid,
					currency, sms_units, sms_rate, sms_fee, staff_count, staff_rate, staff_fee, created_at, updated_at)
				SELECT gen_random_uuid(), 'SYL-' || to_char($2::date, 'YYYY-MM') || '-' ||
						lpad(((SELECT count(*) FROM billing_invoice WHERE period_start = $2) + 1)::text, 4, '0'),
					$1, $2, $3, $4, 'accruing', '', 0, 0, '', 0, 0, '', 0, 0, 'KES', 0, 0, 0, 0, 0, 0, now(), now()
				ON CONFLICT DO NOTHING RETURNING id::text`, isp, start, end, end.AddDate(0, 0, dueAfterDays)).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // made meanwhile, or the number was taken: checked below
			}
			if err != nil {
				return err
			}
			done = true
			_, err = price(ctx, tx, t, id)
			return err
		})
		if err != nil || done {
			return err
		}
		var exists bool
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM billing_invoice WHERE isp_id = $1 AND period_start = $2)`, isp, start).
			Scan(&exists); err != nil || exists {
			return err
		}
	}
	return fmt.Errorf("couldn't number an invoice for %s", isp)
}

// closeInvoice: the month is over; the amount is fixed from the final counts. Nothing owed is paid straight away.
func closeInvoice(ctx context.Context, db *pgxpool.Pool, t Tariffs, site, id string) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var status, isp, number, paidText string
		var start, due time.Time
		err := tx.QueryRow(ctx, `SELECT status, isp_id::text, number, amount_paid::text, period_start, due_date FROM billing_invoice
			WHERE id = $1 FOR UPDATE`, id).Scan(&status, &isp, &number, &paidText, &start, &due)
		if err != nil || status != "accruing" {
			return err
		}
		amount, err := price(ctx, tx, t, id)
		if err != nil {
			return err
		}
		paid, err := Cents(paidText)
		if err != nil {
			return err
		}
		next := "due"
		switch {
		case amount <= 0:
			next = "paid"
		case paid >= amount:
			next = "paid" // paid early (e.g. to end a free trial)
		case paid > 0:
			next = "partially_paid"
		}
		if _, err := tx.Exec(ctx, `UPDATE billing_invoice SET status = $2::text, closed_at = now(), updated_at = now(),
			paid_at = CASE WHEN $2::text = 'paid' THEN COALESCE(paid_at, now()) ELSE paid_at END WHERE id = $1`, id, next); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO billing_invoiceentry (invoice_id, kind, amount, method, reference, from_status, to_status, reason, at)
			VALUES ($1, 'status', 0, '', '', 'accruing', $2, 'Month closed; amount fixed from active customers.', now())`, id, next); err != nil {
			return err
		}
		if next != "due" {
			return nil
		}
		return messages.Notify(ctx, tx, site, messages.Notification{ISP: isp, Kind: "invoice_due", Link: "/settings/billing",
			Title: "Your " + start.Format("January") + " Syltech invoice is ready",
			Body: fmt.Sprintf("Invoice %s: KES %s, due %d %s. Pay by M-Pesa from Settings → Billing.", number, Money(amount),
				due.Day(), due.Format("January"))})
	})
}

// Invoices opens this month's invoice for every active ISP and closes last month's (hourly).
type Invoices struct {
	DB   *pgxpool.Pool
	Site string
	Now  func() time.Time // tests
}

func (b *Invoices) Roll(ctx context.Context) error {
	_, _, err := b.RollNow(ctx)
	return err
}

// RollNow is Roll that says how many invoices it opened and closed (Platform → Billing's "roll now").
func (b *Invoices) RollNow(ctx context.Context) (opened, closed int, err error) {
	now := time.Now()
	if b.Now != nil {
		now = b.Now()
	}
	today := now.In(messages.Nairobi)
	day := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	t, err := LoadTariffs(ctx, b.DB)
	if err != nil {
		return 0, 0, err
	}
	var errs []error
	isps, err := ids(ctx, b.DB, `SELECT i.id::text FROM tenancy_isp i WHERE i.status = 'active' AND NOT EXISTS
		(SELECT 1 FROM billing_invoice v WHERE v.isp_id = i.id AND v.period_start = $1)`, day.AddDate(0, 0, 1-day.Day()))
	if err != nil {
		return 0, 0, err
	}
	for _, isp := range isps {
		if err := open(ctx, b.DB, t, isp, day); err != nil {
			errs = append(errs, err)
		} else {
			opened++
		}
	}
	ended, err := ids(ctx, b.DB, `SELECT id::text FROM billing_invoice WHERE status = 'accruing' AND period_end < $1`, day)
	if err != nil {
		return opened, 0, err
	}
	for _, id := range ended {
		if err := closeInvoice(ctx, b.DB, t, b.Site, id); err != nil {
			errs = append(errs, err)
		} else {
			closed++
		}
	}
	return opened, closed, errors.Join(errs...) // one ISP's problem doesn't stop the others
}

// Current is the ISP's invoice for this month: made on first use, and re-priced from live counts while it
// accrues. Returns its id.
func Current(ctx context.Context, db *pgxpool.Pool, isp string) (string, error) {
	today := time.Now().In(messages.Nairobi)
	start := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	t, err := LoadTariffs(ctx, db)
	if err != nil {
		return "", err
	}
	var id, status string
	err = db.QueryRow(ctx, `SELECT id::text, status FROM billing_invoice WHERE isp_id = $1 AND period_start = $2`, isp, start).Scan(&id, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := open(ctx, db, t, isp, start); err != nil {
			return "", err
		}
		err = db.QueryRow(ctx, `SELECT id::text, status FROM billing_invoice WHERE isp_id = $1 AND period_start = $2`, isp, start).Scan(&id, &status)
	}
	if err != nil || status != "accruing" {
		return id, err
	}
	return id, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		_, err := Price(ctx, tx, t, id)
		return err
	})
}

// Price sets an invoice's lines and amount from today's counts and rates (the caller holds the transaction).
func Price(ctx context.Context, tx pgx.Tx, t Tariffs, id string) (int64, error) {
	return price(ctx, tx, t, id)
}

func ids(ctx context.Context, db *pgxpool.Pool, q string, args ...any) ([]string, error) {
	rows, err := db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// ---- trials ---------------------------------------------------------------------------------------------

// Trials warns ISPs before an unpaid trial ends and locks it when it has (every minute).
type Trials struct {
	DB   *pgxpool.Pool
	Site string
}

func (tr *Trials) Run(ctx context.Context) error {
	return errors.Join(tr.warn(ctx), tr.lock(ctx))
}

// warn: a day before an unpaid trial ends (half-way, for short test trials), one heads-up per trial end.
func (tr *Trials) warn(ctx context.Context) error {
	rows, err := tr.DB.Query(ctx, `SELECT i.id::text, i.trial_ends_at FROM tenancy_isp i
		WHERE i.status = 'active' AND i.paid_at IS NULL AND i.trial_ends_at > now() AND i.trial_ends_at <= now() + interval '1 day'
			AND (now() - i.created_at >= (i.trial_ends_at - i.created_at) / 2 OR i.trial_ends_at - now() <= interval '1 hour')
			AND NOT EXISTS (SELECT 1 FROM notifications_notification n WHERE n.isp_id = i.id AND n.kind = 'trial_ending'
				AND n.created_at > GREATEST(i.created_at, i.trial_ends_at - interval '1 day'))`)
	if err != nil {
		return err
	}
	type due struct {
		id   string
		ends time.Time
	}
	var all []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.ends); err != nil {
			rows.Close()
			return err
		}
		all = append(all, d)
	}
	rows.Close()
	for _, d := range all {
		if err := messages.Notify(ctx, tr.DB, tr.Site, messages.Notification{ISP: d.id, Kind: "trial_ending", Link: "/settings/billing",
			Title: "Your free trial ends soon",
			Body: "It ends " + d.ends.In(messages.Nairobi).Format("Mon 02 Jan, 15:04") +
				". Pay Syltech before then to keep your dashboard and hotspot sales running."}); err != nil {
			return err
		}
	}
	return rows.Err()
}

// lock: unpaid ISPs whose trial ended stop selling and see the "trial ended" screen. (The public hotspot pages
// check the ISP's status on every purchase; their cached listing catches up within 5 minutes.)
func (tr *Trials) lock(ctx context.Context) error {
	ended, err := ids(ctx, tr.DB, `SELECT id::text FROM tenancy_isp WHERE status = 'active' AND paid_at IS NULL AND trial_ends_at <= now()`)
	if err != nil {
		return err
	}
	for _, id := range ended {
		if err := tr.lockOne(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (tr *Trials) lockOne(ctx context.Context, id string) error {
	{
		err := pgx.BeginFunc(ctx, tr.DB, func(tx pgx.Tx) error {
			var name string
			err := tx.QueryRow(ctx, `UPDATE tenancy_isp SET status = 'expired', updated_at = now()
				WHERE id = $1 AND status = 'active' AND paid_at IS NULL RETURNING name`, id).Scan(&name)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // paid meanwhile
			}
			if err != nil {
				return err
			}
			if err := base.Audit(ctx, tx, "isp.trial_ended", id, "ISP", id, name, nil); err != nil {
				return err
			}
			return messages.Notify(ctx, tx, tr.Site, messages.Notification{ISP: id, Kind: "trial_ended", Link: "/settings/billing",
				Title: "Your free trial has ended", Body: "Pay Syltech to keep using your dashboard and selling on your hotspot."})
		})
		return err
	}
}
