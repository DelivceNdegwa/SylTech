package payments

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestHelpers(t *testing.T) {
	jan31 := time.Date(2026, 1, 31, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		unit string
		n    int
		want time.Time
	}{
		{"months", 1, time.Date(2026, 2, 28, 10, 0, 0, 0, time.UTC)},
		{"months", 13, time.Date(2027, 2, 28, 10, 0, 0, 0, time.UTC)},
		{"months", 1 + 12*2, time.Date(2028, 2, 29, 10, 0, 0, 0, time.UTC)},
		{"days", 7, jan31.AddDate(0, 0, 7)},
		{"hours", 3, jan31.Add(3 * time.Hour)},
		{"minutes", 90, jan31.Add(90 * time.Minute)},
	} {
		if got := addPeriod(jan31, c.unit, c.n); !got.Equal(c.want) {
			t.Errorf("%d %s: %v", c.n, c.unit, got)
		}
	}
	for c, want := range map[int64]int64{150: 2, 250: 2, 249: 2, 251: 3, 100: 1, 5050: 50, 5150: 52} {
		if got := shillings(c); got != want {
			t.Errorf("shillings(%d) = %d, want %d", c, got, want)
		}
	}
	for c, want := range map[int64]string{100: "1", 60000: "600", 9950: "99.50", 123456700: "1,234,567"} {
		if got := kes(c); got != want {
			t.Errorf("kes(%d) = %q", c, got)
		}
	}
	if PlainAccount("syl-2026-11 0042") != "SYL2026110042" {
		t.Error("PlainAccount")
	}
	for in, want := range map[string]string{"0712 345-678": "254712345678", "+254112345678": "254112345678",
		"712345678": "254712345678", "0812345678": "", "07123": "", "hello": ""} {
		if got := NormalizePhone(in); got != want {
			t.Errorf("NormalizePhone(%q) = %q", in, got)
		}
	}
	if plain("1 minute Test!", 12, "x") != "1minuteTest" || plain("!!", 5, "Syltech") != "Syltech" {
		t.Error("plain")
	}
	if c, ok := cents(json.Number("1.0")); !ok || c != 100 {
		t.Error("cents")
	}
}

// a pretend Safaricom: counts logins, checks what's sent
func fakeDaraja(t *testing.T, calls *atomic.Int32, last *map[string]any) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/v1/generate":
			calls.Add(1)
			if u, p, _ := r.BasicAuth(); u != "key" || p != "secret" {
				w.WriteHeader(401)
				return
			}
			_, _ = io.WriteString(w, `{"access_token":"tok","expires_in":"3599"}`)
		case "/mpesa/stkpush/v1/processrequest":
			if r.Header.Get("Authorization") != "Bearer tok" {
				w.WriteHeader(401)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(last)
			_, _ = io.WriteString(w, `{"ResponseCode":"0","MerchantRequestID":"m1","CheckoutRequestID":"ws_CO_1"}`)
		default:
			w.WriteHeader(500)
		}
	}))
}

func TestDaraja(t *testing.T) {
	var calls atomic.Int32
	var sent map[string]any
	srv := fakeDaraja(t, &calls, &sent)
	defer srv.Close()
	darajaBase["sandbox"] = srv.URL
	v := &Vault{m: map[string]*entry{}}
	c := &Config{ID: "c1", Gateway: "mpesa", Env: "sandbox", Kind: "paybill", Shortcode: "174379", Version: 2}
	v.m["mpesa:c1"] = &entry{version: 2, secrets: [3]string{"key", "secret", "pass"}, used: time.Now()}
	ctx := context.Background()
	for range 2 {
		m, co, err := v.stkPush(ctx, c, Prompt{Phone: "254712345678", Cents: 250, Reference: "INV 2026-11", Purpose: "Customer pays ISP", CallbackURL: "https://x/cb"})
		if err != nil || m != "m1" || co != "ws_CO_1" {
			t.Fatalf("push: %v %s %s", err, m, co)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("logins: %d (the token should be reused)", calls.Load())
	}
	pw, _ := base64.StdEncoding.DecodeString(sent["Password"].(string))
	if !strings.HasPrefix(string(pw), "174379pass") || sent["Amount"].(float64) != 2 || sent["AccountReference"] != "INV202611" ||
		sent["TransactionDesc"] != "CustomerpaysI" || sent["PartyB"] != "174379" || sent["TransactionType"] != "CustomerPayBillOnline" {
		t.Errorf("payload: %v", sent)
	}
	// a secret change (new version) means decrypting again: with no ring, that's a clean refusal
	c.Version = 3
	v.Ring = nil
	defer func() {
		if recover() != nil {
			t.Error("a stale vault entry must not be used, and a missing ring must not crash")
		}
	}()
	c.enc = [3]string{}
	if _, _, err := v.stkPush(ctx, c, Prompt{Phone: "254712345678", Cents: 100}); err == nil {
		t.Error("empty keys accepted")
	}
}

func TestKopoKopo(t *testing.T) {
	v := &Vault{m: map[string]*entry{}}
	c := &Config{ID: "k1", Gateway: "kopokopo", Env: "sandbox", Version: 1}
	v.m["kopokopo:k1"] = &entry{version: 1, secrets: [3]string{"id", "client-secret", "api-key"}, used: time.Now()}
	body := []byte(`{"data":{"attributes":{"status":"Success"}}}`)
	for _, key := range []string{"client-secret", "api-key"} {
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write(body)
		if !v.k2Signed(context.Background(), c, body, hex.EncodeToString(mac.Sum(nil))) {
			t.Errorf("signature with %s refused", key)
		}
	}
	if v.k2Signed(context.Background(), c, body, "00") || v.k2Signed(context.Background(), c, body, "") {
		t.Error("bad signature accepted")
	}
	if _, err := v.k2Status(context.Background(), c, "https://evil.example/payments/1"); err == nil {
		t.Error("our token would go to another host")
	}
	code, _, meta := k2Outcome(map[string]any{"status": "Success", "event": map[string]any{"resource": map[string]any{"reference": "QK1", "amount": "100.0"}}})
	if code != "0" || meta["MpesaReceiptNumber"] != "QK1" {
		t.Error("k2 success")
	}
	if code, desc, _ := k2Outcome(map[string]any{"status": "Failed", "event": map[string]any{"errors": []any{"Insufficient funds"}}}); code != "k2_failed" || desc != "Insufficient funds" {
		t.Error("k2 failure")
	}
	if code, _, _ := k2Outcome(map[string]any{"status": "Pending"}); code != "" {
		t.Error("pending")
	}
}

// ---- against the test database --------------------------------------------------------------------------------

type fixture struct {
	t             *testing.T
	db            *pgxpool.Pool
	p             *Payments
	isp, sub, pkg string
	price         int64
	months        int
	txs           []string
}

func setup(t *testing.T) *fixture {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, db: db, p: &Payments{DB: db, Vault: &Vault{}, Site: "https://example.test", Base: "https://example.test", Hold: true}}
	var price string
	err = db.QueryRow(ctx, `SELECT p.isp_id::text, p.id::text, p.price::text, p.validity_value FROM packages_package p
		JOIN payments_mpesaconfig c ON c.isp_id = p.isp_id
		WHERE p.kind = 'pppoe' AND p.price > 0 AND p.validity_unit = 'months' ORDER BY p.id LIMIT 1`).Scan(&f.isp, &f.pkg, &price, &f.months)
	if err != nil {
		t.Skip("no PPPoE package with M-Pesa settings in the test database")
	}
	f.price, _ = cents(price)
	user := fmt.Sprintf("go-pay-%d", time.Now().UnixNano()%1e9)
	if err := db.QueryRow(ctx, `INSERT INTO subscribers_subscriber (id, created_at, updated_at, kind, full_name, phone, email, location,
			username, password_enc, mac_address, notes, is_disabled, isp_id, credit, county, subcounty, ward, package_id)
		VALUES (gen_random_uuid(), now(), now(), 'pppoe', 'Pay Test', '254700000001', '', '', $1, '', '', '', false, $2, 0, '', '', '', $3)
		RETURNING id::text`, user, f.isp, f.pkg).Scan(&f.sub); err != nil {
		t.Fatal(err)
	}
	var token *string
	_ = db.QueryRow(ctx, `SELECT c2b_token FROM payments_mpesaconfig WHERE isp_id = $1`, f.isp).Scan(&token)
	if token == nil {
		if _, err := db.Exec(ctx, `UPDATE payments_mpesaconfig SET c2b_token = $2 WHERE isp_id = $1`, f.isp, "go-test-"+user); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.Exec(ctx, `DELETE FROM subscribers_subscription WHERE subscriber_id = $1`, f.sub)
		_, _ = db.Exec(ctx, `DELETE FROM billing_invoiceentry WHERE payment_id = ANY($1::uuid[])`, f.txs)
		_, _ = db.Exec(ctx, `DELETE FROM payments_mpesatransaction WHERE id = ANY($1::uuid[]) OR (purpose = 'c2b' AND reference LIKE 'GOTEST%')
			OR meta->>'subscriber_id' = $2`, f.txs, f.sub)
		_, _ = db.Exec(ctx, `DELETE FROM subscribers_subscriber WHERE id = $1`, f.sub)
		_, _ = db.Exec(ctx, `DELETE FROM audit_auditlog WHERE target_id = $1`, f.sub)
		_, _ = db.Exec(ctx, `DELETE FROM sms_smsmessage WHERE dedupe LIKE 'pay:%' AND created_at > now() - interval '10 minutes' AND isp_id = $1`, f.isp)
		if token == nil {
			_, _ = db.Exec(ctx, `UPDATE payments_mpesaconfig SET c2b_token = NULL WHERE isp_id = $1`, f.isp)
		}
		db.Close()
	})
	return f
}

func (f *fixture) c2bToken() string {
	var tok string
	if err := f.db.QueryRow(context.Background(), `SELECT c2b_token FROM payments_mpesaconfig WHERE isp_id = $1`, f.isp).Scan(&tok); err != nil {
		f.t.Fatal(err)
	}
	return tok
}

// tx adds a payment row as Django's request_payment / start_direct would.
func (f *fixture) tx(purpose, status string, amount int64, meta map[string]any, extra ...string) (id, token string) {
	f.t.Helper()
	isp := &f.isp
	if purpose == "isp_invoice" {
		isp = nil
	}
	checkout := ""
	if len(extra) > 0 {
		checkout = extra[0]
	}
	err := f.db.QueryRow(context.Background(), `INSERT INTO payments_mpesatransaction (id, created_at, updated_at, gateway, config_id,
			isp_id, purpose, reference, phone, amount, charged_amount, test_mode, status, result_code, checkout_request_id,
			callback_token, public_token, merchant_request_id, failure_reason, fulfil_error, meta)
		VALUES (gen_random_uuid(), now(), now(), 'mpesa', (SELECT id FROM payments_mpesaconfig WHERE isp_id = $1), $2, $3, 'GOTEST', '254700000001',
			$4::numeric, $4::numeric, false, $5, '', NULLIF($6, ''), $7, $8, '', '', '', $9)
		RETURNING id::text, callback_token`, f.isp, isp, purpose, fmt.Sprintf("%d.%02d", amount/100, amount%100), status, checkout,
		NewToken(), NewToken(), meta).Scan(&id, &token)
	if err != nil {
		f.t.Fatal(err)
	}
	f.txs = append(f.txs, id)
	return id, token
}

func (f *fixture) row(id string) (status, reason string, fulfilled bool, meta map[string]any) {
	var raw []byte
	if err := f.db.QueryRow(context.Background(), `SELECT status, failure_reason, fulfilled_at IS NOT NULL, meta FROM payments_mpesatransaction
		WHERE id = $1`, id).Scan(&status, &reason, &fulfilled, &raw); err != nil {
		f.t.Fatal(err)
	}
	_ = json.Unmarshal(raw, &meta)
	return
}

func (f *fixture) expiry() (exp *time.Time, periods int, credit string) {
	_ = f.db.QueryRow(context.Background(), `SELECT s.expires_at, (SELECT count(*) FROM subscribers_subscription WHERE subscriber_id = s.id),
		s.credit::text FROM subscribers_subscriber s WHERE s.id = $1`, f.sub).Scan(&exp, &periods, &credit)
	return
}

func callback(code int, checkout, receipt string, amount int64) map[string]any {
	raw := fmt.Sprintf(`{"Body":{"stkCallback":{"MerchantRequestID":"m","CheckoutRequestID":%q,"ResultCode":%d,"ResultDesc":"x",
		"CallbackMetadata":{"Item":[{"Name":"Amount","Value":%d},{"Name":"MpesaReceiptNumber","Value":%q},{"Name":"PhoneNumber","Value":254700000001}]}}}}`,
		checkout, code, amount/100, receipt)
	return Decode([]byte(raw))
}

func TestPromptPaidOnce(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	checkout := "ws_CO_GOTEST" + NewToken()[:8]
	id, token := f.tx("subscriber", "prompted", f.price, map[string]any{"subscriber_id": f.sub, "package_id": f.pkg}, checkout)
	receipt := "GT" + strings.ToUpper(NewToken()[:8])

	// a forged callback (wrong request id) changes nothing
	if err := f.p.MpesaCallback(ctx, token, callback(0, "ws_CO_other", receipt, f.price)); err != nil {
		t.Fatal(err)
	}
	if st, _, _, _ := f.row(id); st != "prompted" {
		t.Fatalf("forged callback applied: %s", st)
	}
	before := time.Now()
	for range 2 { // Safaricom sends it twice
		if err := f.p.MpesaCallback(ctx, token, callback(0, checkout, receipt, f.price)); err != nil {
			t.Fatal(err)
		}
	}
	st, reason, fulfilled, _ := f.row(id)
	exp, periods, _ := f.expiry()
	if st != "paid" || !fulfilled || reason != "" || periods != 1 {
		t.Fatalf("paid: %s %q fulfilled=%v periods=%d", st, reason, fulfilled, periods)
	}
	if want := addPeriod(before, "months", f.months); exp == nil || exp.Sub(want).Abs() > time.Minute {
		t.Fatalf("expiry %v, want about %v", exp, want)
	}
	// the same receipt on another payment counts once
	id2, token2 := f.tx("subscriber", "prompted", f.price, map[string]any{"subscriber_id": f.sub, "package_id": f.pkg}, checkout+"b")
	_ = f.p.MpesaCallback(ctx, token2, callback(0, checkout+"b", receipt, f.price))
	if st, reason, _, _ := f.row(id2); st != "failed" || !strings.HasPrefix(reason, "Duplicate receipt") {
		t.Fatalf("duplicate receipt: %s %q", st, reason)
	}
	// renewing early: the next month starts when this one ends
	id3, token3 := f.tx("subscriber", "prompted", f.price, map[string]any{"subscriber_id": f.sub, "package_id": f.pkg}, checkout+"c")
	_ = f.p.MpesaCallback(ctx, token3, callback(0, checkout+"c", receipt+"C", f.price))
	exp2, periods, _ := f.expiry()
	if st, _, _, _ := f.row(id3); st != "paid" || periods != 2 || !exp2.Equal(addPeriod(*exp, "months", f.months)) {
		t.Fatalf("early renewal: %v -> %v (%d periods)", exp, exp2, periods)
	}
	// a cancelled prompt
	id4, token4 := f.tx("subscriber", "prompted", f.price, map[string]any{"subscriber_id": f.sub, "package_id": f.pkg}, checkout+"d")
	_ = f.p.MpesaCallback(ctx, token4, callback(1032, checkout+"d", "", f.price))
	if st, reason, _, _ := f.row(id4); st != "failed" || reason != "The customer cancelled the prompt." {
		t.Fatalf("cancelled: %s %q", st, reason)
	}
}

func c2b(account, receipt string, amount int64, msisdn string) map[string]any {
	return Decode([]byte(fmt.Sprintf(`{"TransactionType":"Pay Bill","TransID":%q,"TransAmount":"%d.%02d","BusinessShortCode":"600000",
		"BillRefNumber":%q,"MSISDN":%q,"FirstName":"Jane","LastName":"Doe"}`, receipt, amount/100, amount%100, account, msisdn)))
}

func (f *fixture) c2bRow(receipt string) (id string, meta map[string]any) {
	var raw []byte
	_ = f.db.QueryRow(context.Background(), `SELECT id::text, meta FROM payments_mpesatransaction WHERE receipt = $1 OR (raw_callback->>'TransID' = $1)
		ORDER BY created_at LIMIT 1`, receipt).Scan(&id, &raw)
	_ = json.Unmarshal(raw, &meta)
	f.txs = append(f.txs, id)
	return
}

func TestPaybill(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	tok := f.c2bToken()
	var user string
	_ = f.db.QueryRow(ctx, `SELECT username FROM subscribers_subscriber WHERE id = $1`, f.sub).Scan(&user)

	// three months and a bit, typed with the username in capitals: three renewals, the rest stays as credit
	receipt := "GT" + strings.ToUpper(NewToken()[:8])
	for range 2 { // Safaricom retries: recorded once
		if err := f.p.C2B(ctx, tok, c2b(strings.ToUpper(user), receipt, 3*f.price+5000, "254700000009")); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	_ = f.db.QueryRow(ctx, `SELECT count(*) FROM payments_mpesatransaction WHERE receipt = $1`, receipt).Scan(&n)
	_, meta := f.c2bRow(receipt)
	_, periods, credit := f.expiry()
	if n != 1 || periods != 3 || credit != "50.00" || fmt.Sprint(meta["renewed"]) != "3" || meta["payer"] != "Jane Doe" {
		t.Fatalf("paybill credit: rows=%d periods=%d credit=%s meta=%v", n, periods, credit, meta)
	}

	// nobody matches: it waits for the ISP
	other := "GT" + strings.ToUpper(NewToken()[:8])
	_ = f.p.C2B(ctx, tok, c2b("NO-SUCH-ACCOUNT", other, 100, ""))
	if _, meta := f.c2bRow(other); meta["needs_customer"] != true {
		t.Fatalf("unmatched: %v", meta)
	}

	// a hotspot-style "I'll pay at the till" request is matched by its account code; the incoming row steps aside
	waiting, _ := f.tx("subscriber", "awaiting", f.price, map[string]any{"subscriber_id": f.sub, "package_id": f.pkg,
		"direct": true, "account_code": "K7Q2MX"})
	third := "GT" + strings.ToUpper(NewToken()[:8])
	_ = f.p.C2B(ctx, tok, c2b("k7q2-mx", third, f.price, "254799999999"))
	var merged string // the incoming row steps aside: still the test's to clean up
	_ = f.db.QueryRow(ctx, `SELECT id::text FROM payments_mpesatransaction WHERE raw_callback->>'TransID' = $1 AND status = 'merged'`, third).Scan(&merged)
	f.txs = append(f.txs, merged)
	st, _, fulfilled, wmeta := f.row(waiting)
	var incoming string
	_ = f.db.QueryRow(ctx, `SELECT status FROM payments_mpesatransaction WHERE raw_callback->>'TransID' = $1`, third).Scan(&incoming)
	_, periods, _ = f.expiry()
	if st != "paid" || !fulfilled || incoming != "merged" || wmeta["payer"] != "Jane Doe" || periods != 4 {
		t.Fatalf("matched: %s fulfilled=%v incoming=%s periods=%d meta=%v", st, fulfilled, incoming, periods, wmeta)
	}

	// the test account is recorded, never credited
	test := "GT" + strings.ToUpper(NewToken()[:8])
	_ = f.p.C2B(ctx, tok, c2b("syltechtest", test, 100, ""))
	if _, meta := f.c2bRow(test); meta["test"] != true {
		t.Fatalf("test payment: %v", meta)
	}
	// nothing for an unknown address or a nonsense amount
	bad1, bad2 := "BADX"+NewToken()[:6], "BADY"+NewToken()[:6]
	_ = f.p.C2B(ctx, "not-a-token", c2b(user, bad1, 100, ""))
	_ = f.p.C2B(ctx, tok, c2b(user, bad2, 0, ""))
	_ = f.db.QueryRow(ctx, `SELECT count(*) FROM payments_mpesatransaction WHERE receipt IN ($1, $2)`, bad1, bad2).Scan(&n)
	if n != 0 {
		t.Fatal("bad C2B recorded")
	}
}

func TestInvoicePayment(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	var paidAt *time.Time
	var status string
	_ = f.db.QueryRow(ctx, `SELECT paid_at, status FROM tenancy_isp WHERE id = $1`, f.isp).Scan(&paidAt, &status)
	number := fmt.Sprintf("SYL-GOTEST-%d", time.Now().UnixNano()%1e8)
	var inv string
	if err := f.db.QueryRow(ctx, `INSERT INTO billing_invoice (id, created_at, updated_at, number, period_start, period_end, due_date, status,
			status_reason, pppoe_count, pppoe_fee, pppoe_band, hotspot_count, hotspot_fee, hotspot_band, amount, amount_paid, currency,
			isp_id, sms_fee, sms_rate, sms_units, staff_count, staff_fee, staff_rate)
		VALUES (gen_random_uuid(), now(), now(), $1, current_date, current_date, current_date, 'due', '', 0, 0, '', 0, 0, '', 1500, 0, 'KES',
			$2, 0, 0, 0, 0, 0, 0) RETURNING id::text`, number, f.isp).Scan(&inv); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.db.Exec(ctx, `DELETE FROM billing_invoiceentry WHERE invoice_id = $1`, inv)
		_, _ = f.db.Exec(ctx, `DELETE FROM billing_invoice WHERE id = $1`, inv)
		_, _ = f.db.Exec(ctx, `UPDATE tenancy_isp SET paid_at = $2, status = $3 WHERE id = $1`, f.isp, paidAt, status)
		_, _ = f.db.Exec(ctx, `DELETE FROM audit_auditlog WHERE target_id IN ($1, $2)`, inv, f.isp)
		_, _ = f.db.Exec(ctx, `DELETE FROM notifications_notification WHERE isp_id = $1 AND kind = 'invoice_paid' AND title LIKE '%GOTEST%'`, f.isp)
	})
	meta := map[string]any{"invoice_id": inv, "isp_id": f.isp}

	// a failed prompt marks the invoice; a partial payment, then the rest
	fid, ftok := f.tx("isp_invoice", "prompted", 150000, meta, "ws_CO_GOTESTF"+NewToken()[:6])
	_ = f.p.MpesaCallback(ctx, ftok, callback(1, "", "", 0)) // wrong checkout: ignored
	_ = f.p.Apply(ctx, fid, "1", "", nil, nil)
	var st string
	_ = f.db.QueryRow(ctx, `SELECT status FROM billing_invoice WHERE id = $1`, inv).Scan(&st)
	if st != "failed" {
		t.Fatalf("after a failed prompt: %s", st)
	}
	pid, _ := f.tx("isp_invoice", "prompted", 50000, meta)
	_ = f.p.Apply(ctx, pid, "0", "", map[string]any{"MpesaReceiptNumber": "GTI" + strings.ToUpper(NewToken()[:7]), "Amount": json.Number("500")}, nil)
	var paid string
	_ = f.db.QueryRow(ctx, `SELECT status, amount_paid::text FROM billing_invoice WHERE id = $1`, inv).Scan(&st, &paid)
	if st != "partially_paid" || paid != "500.00" {
		t.Fatalf("partial: %s %s", st, paid)
	}
	// the rest, paid to Syltech's paybill with the invoice number typed loosely
	var syltechTok *string
	_ = f.db.QueryRow(ctx, `SELECT c2b_token FROM payments_mpesaconfig WHERE isp_id IS NULL`).Scan(&syltechTok)
	rid, _ := f.tx("isp_invoice", "prompted", 100000, meta)
	_ = f.p.Apply(ctx, rid, "0", "", map[string]any{"MpesaReceiptNumber": "GTJ" + strings.ToUpper(NewToken()[:7])}, nil)
	var ispPaid bool
	_ = f.db.QueryRow(ctx, `SELECT v.status, v.amount_paid::text, i.paid_at IS NOT NULL FROM billing_invoice v JOIN tenancy_isp i ON i.id = v.isp_id
		WHERE v.id = $1`, inv).Scan(&st, &paid, &ispPaid)
	var entries int
	_ = f.db.QueryRow(ctx, `SELECT count(*) FROM billing_invoiceentry WHERE invoice_id = $1`, inv).Scan(&entries)
	if st != "paid" || paid != "1500.00" || !ispPaid || entries != 3 {
		t.Fatalf("paid: %s %s ispPaid=%v entries=%d", st, paid, ispPaid, entries)
	}
	// delivering twice changes nothing
	_, _ = f.db.Exec(ctx, `UPDATE payments_mpesatransaction SET fulfilled_at = NULL WHERE id = $1`, rid)
	f.p.Fulfil(ctx, rid)
	_ = f.db.QueryRow(ctx, `SELECT amount_paid::text FROM billing_invoice WHERE id = $1`, inv).Scan(&paid)
	if paid != "1500.00" {
		t.Fatalf("paid twice: %s", paid)
	}
	_ = syltechTok
}

func TestSenderSafety(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	s := f.p.Sender()
	held, _ := f.tx("subscriber", "queued", 100, map[string]any{})
	old, _ := f.tx("subscriber", "queued", 100, map[string]any{})
	_, _ = f.db.Exec(ctx, `UPDATE payments_mpesatransaction SET created_at = now() - interval '1 hour' WHERE id = $1`, old)
	if err := s.Send(ctx); err != nil {
		t.Fatal(err)
	}
	if st, reason, _, _ := f.row(held); st != "failed" || !strings.Contains(reason, "test server") {
		t.Fatalf("held: %s %q", st, reason)
	}
	if st, reason, _, _ := f.row(old); st != "failed" || !strings.Contains(reason, "in time") {
		t.Fatalf("stale prompt: %s %q", st, reason)
	}
	// reconcile: an unpaid "I'll pay at the till" closes after its window
	waiting, _ := f.tx("subscriber", "awaiting", 100, map[string]any{"direct": true})
	_, _ = f.db.Exec(ctx, `UPDATE payments_mpesatransaction SET created_at = now() - interval '31 minutes' WHERE id = $1`, waiting)
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if st, reason, _, _ := f.row(waiting); st != "failed" || !strings.HasPrefix(reason, "No payment arrived") {
		t.Fatalf("awaiting: %s %q", st, reason)
	}
}
