package payments

// Starting a payment (apps/payments/services.py request_payment / start_direct / payment_ways): record what is
// expected; syld's sender rings the phone within a second, or Safaricom's confirmation completes a till/paybill
// payment the customer makes themselves.

import (
	"context"
	"crypto/rand"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/billing"
)

// ---- test mode (Platform → Security): prompts ask for a token amount; bills keep the real one ------------------

type gatewayMode struct {
	test   bool
	charge int64 // cents
}

var modes struct {
	sync.Mutex
	until time.Time
	m     map[string]gatewayMode
}

// Mode: whether a gateway is in test mode and what a test prompt charges. Read from the settings row, at most
// every 5 seconds (as Django did).
func Mode(ctx context.Context, db *pgxpool.Pool, debug bool, gateway string) (gatewayMode, error) {
	modes.Lock()
	defer modes.Unlock()
	if time.Now().Before(modes.until) {
		return modes.m[gateway], nil
	}
	var mp, kk string
	var cm, ck int64
	err := db.QueryRow(ctx, `SELECT mode_mpesa, mode_kopokopo, test_charge_mpesa, test_charge_kopokopo
		FROM security_securitysettings WHERE id = 1`).Scan(&mp, &kk, &cm, &ck)
	if errors.Is(err, pgx.ErrNoRows) { // never saved: the safe default (Django's default_payment_mode)
		mp, kk, cm, ck = "prod", "prod", 1, 1
		if debug {
			mp, kk = "dev", "dev"
		}
	} else if err != nil {
		return gatewayMode{}, err
	}
	modes.m = map[string]gatewayMode{"mpesa": {mp == "dev", cm * 100}, "kopokopo": {kk == "dev", ck * 100}}
	modes.until = time.Now().Add(5 * time.Second)
	return modes.m[gateway], nil
}

// ForgetMode drops the cached mode (the setting changed).
func ForgetMode() {
	modes.Lock()
	modes.until = time.Time{}
	modes.Unlock()
}

// ---- which ways an ISP takes payments --------------------------------------------------------------------------

// Setup: an ISP's payment settings, as far as taking payments goes (no secrets are read, only whether they're set).
type Setup struct {
	Gateway string // chosen: mpesa | kopokopo
	Mpesa   *MpesaSetup
	K2      *K2Setup
}

type MpesaSetup struct {
	ID, Kind, Environment, Number string
	Ready, Direct                 bool
	Registered                    bool // Safaricom tells Syltech about payments to the number (C2B registered)
}

type K2Setup struct {
	ID, Environment string
	Ready           bool
}

// When a gateway's settings can take payments, as SQL over its config row (constants: no values in them).
const (
	mpesaNumber = `shortcode <> '' AND (kind = 'paybill' OR till_number <> '')`
	mpesaKeys   = `consumer_key_enc <> '' AND consumer_secret_enc <> ''`
	// MpesaNumberSQL / MpesaKeysSQL: a number customers can pay, and the Daraja keys (enough for till/paybill payments).
	MpesaNumberSQL = mpesaNumber
	MpesaKeysSQL   = mpesaKeys
	// MpesaPromptsSQL: can send prompts (number, Daraja keys and the Lipa Na M-Pesa Online passkey).
	MpesaPromptsSQL = `use_prompts AND ` + mpesaNumber + ` AND ` + mpesaKeys + ` AND passkey_enc <> ''`
	// MpesaDirectSQL: customers can pay the till/paybill themselves and Safaricom tells Syltech (C2B registered).
	MpesaDirectSQL = `use_direct AND ` + mpesaNumber + ` AND ` + mpesaKeys + ` AND c2b_registered_at IS NOT NULL`
	// K2ReadySQL: Kopo Kopo prompts (till and the three keys).
	K2ReadySQL = `till_number <> '' AND client_id_enc <> '' AND client_secret_enc <> '' AND api_key_enc <> ''`
)

// Test: the gateway is in test mode.
func (m gatewayMode) Test() bool { return m.test }

// Charge: what a test prompt asks for, in cents.
func (m gatewayMode) Charge() int64 { return m.charge }

// ConfigOf reads an ISP's payment setup (nil isp: Syltech's own).
func ConfigOf(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, isp *string) (*Setup, error) {
	s := &Setup{Gateway: "mpesa"}
	err := q.QueryRow(ctx, `SELECT gateway FROM payments_paymentprofile WHERE isp_id IS NOT DISTINCT FROM $1::uuid LIMIT 1`, isp).Scan(&s.Gateway)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	m := &MpesaSetup{}
	err = q.QueryRow(ctx, `SELECT id::text, kind, environment, COALESCE(NULLIF(c2b_shortcode, ''), CASE WHEN kind = 'till' THEN till_number ELSE shortcode END),
			`+MpesaPromptsSQL+`, `+MpesaDirectSQL+`, c2b_registered_at IS NOT NULL
		FROM payments_mpesaconfig WHERE isp_id IS NOT DISTINCT FROM $1::uuid LIMIT 1`, isp).
		Scan(&m.ID, &m.Kind, &m.Environment, &m.Number, &m.Ready, &m.Direct, &m.Registered)
	if err == nil {
		s.Mpesa = m
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	k := &K2Setup{}
	err = q.QueryRow(ctx, `SELECT id::text, environment, `+K2ReadySQL+`
		FROM payments_kopokopoconfig WHERE isp_id IS NOT DISTINCT FROM $1::uuid LIMIT 1`, isp).Scan(&k.ID, &k.Environment, &k.Ready)
	if err == nil {
		s.K2 = k
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return s, nil
}

// Prompt: the chosen gateway can ring the customer's phone.
func (s *Setup) Prompt() bool {
	if s.Gateway == "kopokopo" {
		return s.K2 != nil && s.K2.Ready
	}
	return s.Mpesa != nil && s.Mpesa.Ready
}

// DirectReady: customers can pay the till/paybill themselves (and Safaricom tells Syltech).
func (s *Setup) DirectReady() bool { return s.Mpesa != nil && s.Mpesa.Direct }

// Ways is what the hotspot page shows: {"prompt": bool, "direct": {kind, number} | null}.
func (s *Setup) Ways() map[string]any {
	var direct any
	if s.DirectReady() {
		direct = map[string]string{"kind": s.Mpesa.Kind, "number": s.Mpesa.Number}
	}
	return map[string]any{"prompt": s.Prompt(), "direct": direct}
}

// ---- recording a payment ---------------------------------------------------------------------------------------

// Started is a recorded payment, as the buyer's page needs it.
type Started struct {
	ID, Token       string
	Amount, Charged string // what it costs, and what the prompt asks for ("1" in test mode, as Django wrote it)
	TestMode        bool
	Kind, Number    string // direct payments: where to pay
	Account         string // paybill: the account to type
}

func chargeText(m gatewayMode, amount int64) (int64, string) {
	if m.test {
		return m.charge, strconv.FormatInt(m.charge/100, 10) // whole shillings: Django wrote Decimal(int), no places
	}
	return amount, billing.Numeric(amount)
}

// Request records a prompt for syld's sender (which sends it within a second). Error codes as Django's.
func Request(ctx context.Context, db *pgxpool.Pool, debug bool, isp, purpose, phone string, amount int64, reference string, meta map[string]any) (*Started, error) {
	return RequestBy(ctx, db, debug, isp, purpose, phone, amount, reference, meta, nil)
}

// RequestBy is Request sent by a staff member (recorded on the payment).
func RequestBy(ctx context.Context, db *pgxpool.Pool, debug bool, isp, purpose, phone string, amount int64, reference string, meta map[string]any, by *string) (*Started, error) {
	return RequestFor(ctx, db, debug, &isp, purpose, phone, amount, reference, meta, by)
}

// RequestFor is RequestBy for any owner of the money: an ISP, or Syltech itself (nil isp: an ISP paying its invoice).
func RequestFor(ctx context.Context, db *pgxpool.Pool, debug bool, isp *string, purpose, phone string, amount int64, reference string, meta map[string]any, by *string) (*Started, error) {
	s, err := ConfigOf(ctx, db, isp)
	if err != nil {
		return nil, err
	}
	if !s.Prompt() {
		return nil, &Refused{"payments_not_configured", "Payments aren't set up yet."}
	}
	return request(ctx, db, debug, isp, s, purpose, phone, amount, reference, meta, by)
}

// RequestTest: a settings page's test prompt through one gateway (chosen or not), by a staff member.
func RequestTest(ctx context.Context, db *pgxpool.Pool, debug bool, isp *string, gateway, phone string, amount int64, by *string) (*Started, error) {
	s, err := ConfigOf(ctx, db, isp)
	if err != nil {
		return nil, err
	}
	s.Gateway = gateway
	if !s.Prompt() {
		return nil, &Refused{"prompts_off", "M-Pesa prompts are off for this account (or the passkey is missing)."}
	}
	return request(ctx, db, debug, isp, s, "test", phone, amount, "TEST", map[string]any{}, by)
}

func request(ctx context.Context, db *pgxpool.Pool, debug bool, isp *string, s *Setup, purpose, phone string, amount int64, reference string,
	meta map[string]any, by *string) (*Started, error) {
	m, err := Mode(ctx, db, debug, s.Gateway)
	if err != nil {
		return nil, err
	}
	charge, text := chargeText(m, amount)
	var cfg, k2 *string
	if s.Gateway == "kopokopo" {
		k2 = &s.K2.ID
	} else {
		cfg = &s.Mpesa.ID
	}
	out := &Started{Token: NewToken(), Amount: billing.Numeric(amount), Charged: text, TestMode: m.test}
	err = db.QueryRow(ctx, `INSERT INTO payments_mpesatransaction (id, created_at, updated_at, purpose, reference, phone, amount,
			status, callback_token, merchant_request_id, result_code, failure_reason, gateway, test_mode, config_id, k2_config_id,
			isp_id, charged_amount, fulfil_error, meta, public_token, initiated_by_id)
		VALUES (gen_random_uuid(), now(), now(), $1, $2, $3, $4::numeric, 'queued', $5, '', '', '', $6, $7, $8, $9, $10,
			$11::numeric, '', $12, $13, $14) RETURNING id::text`,
		purpose, cut(reference, 64), phone, billing.Numeric(amount), NewToken(), s.Gateway, m.test, cfg, k2, isp,
		billing.Numeric(charge), meta, out.Token, by).Scan(&out.ID)
	return out, err
}

const accountAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // no 0/O or 1/I to confuse

func accountCode() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = accountAlphabet[int(b[i])%len(accountAlphabet)] // 256 = 8·32: no bias
	}
	return string(b)
}

// Direct records a till/paybill payment the customer will make themselves; Safaricom's confirmation completes it.
func Direct(ctx context.Context, db *pgxpool.Pool, debug bool, isp, purpose, phone string, amount int64, reference string, meta map[string]any) (*Started, error) {
	return DirectFor(ctx, db, debug, &isp, purpose, phone, amount, reference, "", meta, nil)
}

// DirectFor is Direct for any owner of the money (nil: Syltech), with the paybill account to type when it is
// fixed (an invoice: its number) and who said they'd pay.
func DirectFor(ctx context.Context, db *pgxpool.Pool, debug bool, isp *string, purpose, phone string, amount int64, reference, account string,
	meta map[string]any, by *string) (*Started, error) {
	s, err := ConfigOf(ctx, db, isp)
	if err != nil {
		return nil, err
	}
	if !s.DirectReady() {
		return nil, &Refused{"direct_off", "Till or paybill payments aren't switched on here yet."}
	}
	m, err := Mode(ctx, db, debug, "mpesa")
	if err != nil {
		return nil, err
	}
	charge, text := chargeText(m, amount)
	code := ""
	if s.Mpesa.Kind == "paybill" {
		if code = account; code == "" {
			code = accountCode()
		}
	}
	if reference == "" {
		reference = code
	}
	all := map[string]any{}
	for k, v := range meta {
		all[k] = v
	}
	all["direct"], all["account_code"], all["kind"], all["number"] = true, code, s.Mpesa.Kind, s.Mpesa.Number
	out := &Started{Token: NewToken(), Amount: billing.Numeric(amount), Charged: text, TestMode: m.test,
		Kind: s.Mpesa.Kind, Number: s.Mpesa.Number, Account: code}
	err = db.QueryRow(ctx, `INSERT INTO payments_mpesatransaction (id, created_at, updated_at, purpose, reference, phone, amount,
			status, callback_token, merchant_request_id, result_code, failure_reason, gateway, test_mode, config_id,
			isp_id, charged_amount, fulfil_error, meta, public_token, initiated_by_id)
		VALUES (gen_random_uuid(), now(), now(), $1, $2, $3, $4::numeric, 'awaiting', $5, '', '', '', 'mpesa', $6, $7, $8,
			$9::numeric, '', $10, $11, $12) RETURNING id::text`,
		purpose, cut(reference, 64), phone, billing.Numeric(amount), NewToken(), m.test, s.Mpesa.ID, isp,
		billing.Numeric(charge), all, out.Token, by).Scan(&out.ID)
	return out, err
}

// Refused: a payment that can't start, with the code the pages know.
type Refused struct{ Code, Message string }

func (r *Refused) Error() string { return r.Message }
