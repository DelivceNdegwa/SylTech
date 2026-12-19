package billing

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestCents(t *testing.T) {
	for in, want := range map[string]int64{"0": 0, "12": 1200, "12.5": 1250, "12.50": 1250, "-3.25": -325, "0.07": 7, "1500.000": 150000} {
		if got, err := Cents(in); err != nil || got != want {
			t.Errorf("%s: %d %v", in, got, err)
		}
	}
	if _, err := Cents("1.005"); err == nil {
		t.Error("more than two places must not be rounded silently")
	}
	if Numeric(150005) != "1500.05" || Numeric(-7) != "-0.07" || Money(123456789) != "1,234,567.89" || Money(5000) != "50.00" {
		t.Error(Numeric(150005), Numeric(-7), Money(123456789))
	}
}

func TestBill(t *testing.T) {
	fifty, hundred := 50, 100
	tariffs := Tariffs{
		"pppoe":   {{Start: 0, UpTo: &fifty, Fee: 100000, Currency: "KES"}, {Start: 51, UpTo: &hundred, Fee: 150000, PerSub: 1050, Currency: "KES"}},
		"hotspot": {{Start: 0, UpTo: nil, Fee: 50000, PerSub: 25, Currency: "KES"}},
	}
	p, h, total, cur := Bill(map[string]int{"pppoe": 60, "hotspot": 0}, tariffs)
	if p.Fee != 150000+60*1050 || p.Band.Label() != "51–100" || h.Fee != 0 || h.Band != nil || total != p.Fee || cur != "KES" {
		t.Fatal(p, h, total)
	}
	p, _, _, _ = Bill(map[string]int{"pppoe": 500}, tariffs) // above the last band: the last band's price
	if p.Band.Label() != "51–100" || p.Fee != 150000+500*1050 {
		t.Fatal(p)
	}
	if b := BandFor(3, tariffs["pppoe"]); b.Label() != "1–50" {
		t.Fatal(b.Label())
	}
}

func db(t *testing.T) *pgxpool.Pool {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	p, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func newISP(t *testing.T, p *pgxpool.Pool, trialEnds time.Time) string {
	ctx := context.Background()
	var id string
	if err := p.QueryRow(ctx, `INSERT INTO tenancy_isp SELECT (jsonb_populate_record(NULL::tenancy_isp, to_jsonb(i) ||
			jsonb_build_object('id', gen_random_uuid(), 'slug', 'go-bill-' || substr(md5(random()::text), 1, 10), 'name', 'Kilele Net',
				'status', 'active', 'paid_at', NULL, 'trial_ends_at', $1::timestamptz, 'created_at', $1::timestamptz - interval '14 days',
				'addons', '{}'::jsonb, 'notify_prefs', '{}'::jsonb))).*
		FROM (SELECT * FROM tenancy_isp LIMIT 1) i RETURNING id::text`, trialEnds).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM billing_invoiceentry WHERE invoice_id IN (SELECT id FROM billing_invoice WHERE isp_id = $1)`,
			`DELETE FROM billing_invoice WHERE isp_id = $1`, `DELETE FROM notifications_notification WHERE isp_id = $1`,
			`DELETE FROM mail_email WHERE isp_id = $1`, `DELETE FROM audit_auditlog WHERE isp_id = $1 OR target_id = $1::text`,
			`DELETE FROM subscribers_subscriber WHERE isp_id = $1`, `DELETE FROM tenancy_isp WHERE id = $1`} {
			if _, err := p.Exec(ctx, q, id); err != nil {
				t.Error(q, err)
			}
		}
	})
	return id
}

func TestInvoiceOpensAccruesAndCloses(t *testing.T) {
	p := db(t)
	ctx := context.Background()
	isp := newISP(t, p, time.Now().Add(-30*24*time.Hour))
	for i := range 3 { // three active home customers, one expired
		ends := "now() + interval '10 days'"
		if i == 2 {
			ends = "now() - interval '1 day'"
		}
		if _, err := p.Exec(ctx, `INSERT INTO subscribers_subscriber SELECT (jsonb_populate_record(NULL::subscribers_subscriber, to_jsonb(s) ||
			jsonb_build_object('id', gen_random_uuid(), 'isp_id', $1::uuid, 'kind', 'pppoe', 'username', 'go-bill-' || $2::int,
				'mac_address', '', 'is_disabled', false, 'router_id', NULL, 'package_id', NULL, 'expires_at', `+ends+`))).*
			FROM (SELECT * FROM subscribers_subscriber LIMIT 1) s`, isp, i); err != nil {
			t.Fatal(err)
		}
	}
	tariffs, err := loadTariffs(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	pp, _, total, _ := Bill(map[string]int{"pppoe": 2}, tariffs)
	last := time.Now().AddDate(0, -1, 0)
	if err := open(ctx, p, tariffs, isp, last); err != nil {
		t.Fatal(err)
	}
	if err := open(ctx, p, tariffs, isp, last); err != nil { // already there: nothing more
		t.Fatal(err)
	}
	var id, number, status, amount, band string
	var count, n int
	if err := p.QueryRow(ctx, `SELECT id::text, number, status, amount::text, pppoe_band, pppoe_count, (SELECT count(*) FROM billing_invoice WHERE isp_id = $1)
		FROM billing_invoice WHERE isp_id = $1`, isp).Scan(&id, &number, &status, &amount, &band, &count, &n); err != nil {
		t.Fatal(err)
	}
	if n != 1 || status != "accruing" || count != 2 || amount != Numeric(total) || band != pp.Band.Label() ||
		!strings.HasPrefix(number, "SYL-"+last.Format("2006-01")+"-") {
		t.Fatal(n, status, count, amount, band, number)
	}
	if err := closeInvoice(ctx, p, tariffs, "https://syl.example", id); err != nil {
		t.Fatal(err)
	}
	var entries, notes int
	_ = p.QueryRow(ctx, `SELECT status, (SELECT count(*) FROM billing_invoiceentry WHERE invoice_id = $1 AND to_status = status),
		(SELECT count(*) FROM notifications_notification WHERE isp_id = $2 AND kind = 'invoice_due' AND body LIKE 'Invoice ' || number || ': KES %')
		FROM billing_invoice WHERE id = $1`, id, isp).Scan(&status, &entries, &notes)
	want, wantNotes := "due", 1
	if total == 0 {
		want, wantNotes = "paid", 0
	}
	if status != want || entries != 1 || notes != wantNotes {
		t.Fatal(status, entries, notes)
	}
}

func TestTrialsWarnThenLock(t *testing.T) {
	p := db(t)
	ctx := context.Background()
	soon := newISP(t, p, time.Now().Add(3*time.Hour))
	ended := newISP(t, p, time.Now().Add(-time.Minute))
	tr := &Trials{DB: p, Site: "https://syl.example"}
	for range 2 { // the heads-up goes once per trial end
		if err := tr.warn(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := tr.lockOne(ctx, ended); err != nil {
		t.Fatal(err)
	}
	var warned, status string
	var warnings, audits int
	_ = p.QueryRow(ctx, `SELECT (SELECT count(*) FROM notifications_notification WHERE isp_id = $1 AND kind = 'trial_ending'),
		(SELECT body FROM notifications_notification WHERE isp_id = $1 AND kind = 'trial_ending' LIMIT 1),
		(SELECT status FROM tenancy_isp WHERE id = $2), (SELECT count(*) FROM audit_auditlog WHERE action = 'isp.trial_ended' AND target_id = $2::text)`,
		soon, ended).Scan(&warnings, &warned, &status, &audits)
	if warnings != 1 || !strings.HasPrefix(warned, "It ends ") || status != "expired" || audits != 1 {
		t.Fatal(warnings, warned, status, audits)
	}
	var paid bool // paying in the meantime wins: a paid ISP is never locked
	_ = pgx.BeginFunc(ctx, p, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tenancy_isp SET status = 'active', paid_at = now() WHERE id = $1`, ended)
		return err
	})
	_ = tr.lockOne(ctx, ended)
	_ = p.QueryRow(ctx, `SELECT status = 'active' FROM tenancy_isp WHERE id = $1`, ended).Scan(&paid)
	if !paid {
		t.Fatal("a paid ISP was locked")
	}
}
