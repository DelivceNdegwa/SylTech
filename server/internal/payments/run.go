package payments

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"syltech/internal/billing"
)

// ---- callbacks ----------------------------------------------------------------------------------------------

// Decode reads a provider's JSON body keeping numbers exact.
func Decode(raw []byte) map[string]any {
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	var body map[string]any
	if d.Decode(&body) != nil || body == nil {
		return map[string]any{}
	}
	return body
}

func obj(m map[string]any, k string) map[string]any {
	o, _ := m[k].(map[string]any)
	if o == nil {
		return map[string]any{}
	}
	return o
}

// MpesaCallback: Safaricom's result for one prompt. The address carries the payment's own unguessable token and
// the CheckoutRequestID must match; anything else is ignored.
func (p *Payments) MpesaCallback(ctx context.Context, token string, body map[string]any) error {
	cb := obj(obj(body, "Body"), "stkCallback")
	if len(cb) == 0 {
		return nil
	}
	var id string
	var checkout *string
	err := p.DB.QueryRow(ctx, `SELECT id::text, checkout_request_id FROM payments_mpesatransaction
		WHERE callback_token = $1 AND gateway = 'mpesa'`, token).Scan(&id, &checkout)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if checkout == nil || str(cb["CheckoutRequestID"]) != *checkout {
		return nil
	}
	items := map[string]any{}
	if list, ok := obj(cb, "CallbackMetadata")["Item"].([]any); ok {
		for _, it := range list {
			if m, ok := it.(map[string]any); ok {
				items[str(m["Name"])] = m["Value"]
			}
		}
	}
	return p.Apply(ctx, id, str(cb["ResultCode"]), str(cb["ResultDesc"]), items, body)
}

// KopoKopoCallback: Kopo Kopo's result, signed with our secret. false means "not ours" (answered 401).
func (p *Payments) KopoKopoCallback(ctx context.Context, token string, raw []byte, signature string) (bool, error) {
	var id string
	var checkout *string
	c := &Config{Gateway: "kopokopo"}
	err := p.DB.QueryRow(ctx, `SELECT t.id::text, t.checkout_request_id, k.id::text, k.environment, k.till_number,
			k.secrets_version, k.client_id_enc, k.client_secret_enc, k.api_key_enc, k.isp_id::text
		FROM payments_mpesatransaction t JOIN payments_kopokopoconfig k ON k.id = t.k2_config_id
		WHERE t.callback_token = $1 AND t.gateway = 'kopokopo'`, token).
		Scan(&id, &checkout, &c.ID, &c.Env, &c.Till, &c.Version, &c.enc[0], &c.enc[1], &c.enc[2], &c.ISP)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !p.Vault.k2Signed(ctx, c, raw, signature) {
		return false, nil
	}
	body := Decode(raw)
	attrs := obj(obj(body, "data"), "attributes")
	self := str(obj(attrs, "_links")["self"])
	if checkout != nil && *checkout != "" && self != "" && self != *checkout {
		return false, nil
	}
	if code, desc, meta := k2Outcome(attrs); code != "" {
		return true, p.Apply(ctx, id, code, desc, meta, body)
	}
	return true, nil
}

// C2B: a payment made straight to a till or paybill (Safaricom's confirmation). Recorded once per receipt
// (Safaricom retries), then fulfilled: matched to a waiting customer, a customer account, or an invoice.
func (p *Payments) C2B(ctx context.Context, token string, body map[string]any) error {
	receipt := cut(str(body["TransID"]), 20)
	amount, ok := cents(body["TransAmount"])
	if token == "" || receipt == "" || !ok || amount <= 0 {
		return nil
	}
	msisdn := str(body["MSISDN"])
	phone := ""
	if len(msisdn) == 12 && strings.Trim(msisdn, "0123456789") == "" {
		phone = msisdn // newer APIs send a hash instead of the number
	}
	var names []string
	for _, k := range []string{"FirstName", "MiddleName", "LastName"} {
		if v := strings.TrimSpace(str(body[k])); v != "" {
			names = append(names, v)
		}
	}
	account := cut(str(body["BillRefNumber"]), 64)
	meta := map[string]any{"account": account, "payer": cut(strings.Join(names, " "), 80), "msisdn": cut(msisdn, 80),
		"type": cut(str(body["TransactionType"]), 30)}
	var id string
	err := p.DB.QueryRow(ctx, `INSERT INTO payments_mpesatransaction (id, created_at, updated_at, gateway, config_id, isp_id,
			purpose, reference, phone, amount, charged_amount, test_mode, status, result_code, receipt, paid_at, raw_callback,
			checkout_request_id, callback_token, public_token, merchant_request_id, failure_reason, fulfil_error, meta)
		SELECT gen_random_uuid(), now(), now(), 'mpesa', c.id, c.isp_id, 'c2b', $2, $3, $4::numeric, $4::numeric, false, 'paid',
			'0', $5, now(), $6, NULL, $7, $8, '', '', '', $9
		FROM payments_mpesaconfig c WHERE c.c2b_token = $1
		ON CONFLICT (receipt) DO NOTHING RETURNING id::text`,
		token, account, phone, billing.Numeric(amount), receipt, body, NewToken(), NewToken(), meta).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // unknown address, or this receipt was already recorded
	}
	if err != nil {
		return err
	}
	p.Fulfil(ctx, id)
	return nil
}

// ---- sending prompts ----------------------------------------------------------------------------------------

const (
	maxSendAge  = 5 * time.Minute // older than this, a waiting prompt is failed rather than sent
	queryAfter  = 75 * time.Second
	queryEvery  = 2 * time.Minute // Safaricom rate-limits status queries
	giveUpAfter = 6 * time.Hour
	parallel    = 8
)

type Sender struct {
	*Payments
	mu       sync.Mutex
	inflight map[string]bool
	retry    map[string]retryState
	asked    map[string]time.Time
}

type retryState struct {
	n    int
	next time.Time
}

func (p *Payments) Sender() *Sender {
	return &Sender{Payments: p, inflight: map[string]bool{}, retry: map[string]retryState{}, asked: map[string]time.Time{}}
}

func (s *Sender) claim(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight[id] || time.Now().Before(s.retry[id].next) {
		return false
	}
	s.inflight[id] = true
	return true
}

func (s *Sender) release(id string) {
	s.mu.Lock()
	delete(s.inflight, id)
	s.mu.Unlock()
}

// Send sends waiting prompts, several at once so one slow provider doesn't hold up the others.
func (s *Sender) Send(ctx context.Context) error {
	rows, err := s.DB.Query(ctx, `SELECT id::text FROM payments_mpesatransaction WHERE status = 'queued' ORDER BY created_at LIMIT 50`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, parallel)
	for _, id := range ids {
		if !s.claim(id) {
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots; s.release(id) }()
			if err := s.send(ctx, id); err != nil && !errors.Is(err, context.Canceled) {
				slog.Error("payment prompt", "payment", id, "err", err)
			}
		})
	}
	wg.Wait()
	return nil
}

func (p *Payments) loadConfig(ctx context.Context, t *Tx) (*Config, error) {
	c := &Config{Gateway: t.Gateway}
	var err error
	if t.Gateway == "kopokopo" {
		err = p.DB.QueryRow(ctx, `SELECT k.id::text, k.environment, k.till_number, k.secrets_version, k.client_id_enc,
			k.client_secret_enc, k.api_key_enc, k.isp_id::text FROM payments_mpesatransaction t
			JOIN payments_kopokopoconfig k ON k.id = t.k2_config_id WHERE t.id = $1`, t.ID).
			Scan(&c.ID, &c.Env, &c.Till, &c.Version, &c.enc[0], &c.enc[1], &c.enc[2], &c.ISP)
	} else {
		err = p.DB.QueryRow(ctx, `SELECT c.id::text, c.environment, c.kind, c.shortcode, c.till_number, c.account_label,
			c.secrets_version, c.consumer_key_enc, c.consumer_secret_enc, c.passkey_enc, c.isp_id::text
			FROM payments_mpesatransaction t JOIN payments_mpesaconfig c ON c.id = t.config_id WHERE t.id = $1`, t.ID).
			Scan(&c.ID, &c.Env, &c.Kind, &c.Shortcode, &c.Till, &c.Label, &c.Version, &c.enc[0], &c.enc[1], &c.enc[2], &c.ISP)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fail("This payment's gateway settings are gone.", "no_config", false)
	}
	return c, err
}

func (s *Sender) send(ctx context.Context, id string) error {
	t, err := scanTx(s.DB.QueryRow(ctx, `SELECT `+txCols+` FROM payments_mpesatransaction WHERE id = $1 AND status = 'queued'`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var token, slug string
	if err := s.DB.QueryRow(ctx, `SELECT t.callback_token, COALESCE(i.slug, '') FROM payments_mpesatransaction t
		LEFT JOIN tenancy_isp i ON i.id = t.isp_id WHERE t.id = $1`, id).Scan(&token, &slug); err != nil {
		return err
	}
	if s.Debug && strings.HasPrefix(slug, "demo-") { // the "phone" is the /dev/phone page: nothing is sent
		_, err := s.DB.Exec(ctx, `UPDATE payments_mpesatransaction SET status = 'prompted', checkout_request_id = $2
			WHERE id = $1 AND status = 'queued'`, id, "SIM-"+id)
		return err
	}
	if time.Since(t.Created) > maxSendAge {
		return s.failPrompt(ctx, t, fail("The prompt wasn't sent in time. Please try again.", "stale", false))
	}
	if s.Hold {
		return s.failPrompt(ctx, t, fail("Payments are switched off on this test server.", "held", false))
	}
	cfg, err := s.loadConfig(ctx, t)
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			return s.failPrompt(ctx, t, e)
		}
		return err
	}
	ref := t.Reference
	if ref == "" {
		ref = "Syltech"
	}
	prompt := Prompt{Phone: t.Phone, Cents: t.Charge, Reference: ref, Purpose: purposeLabel[t.Purpose],
		CallbackURL: strings.TrimRight(s.Base, "/") + "/api/v1/payments/" + t.Gateway + "/callback/" + token}
	var merchant, checkout string
	if t.Gateway == "kopokopo" {
		checkout, err = s.Vault.k2Push(ctx, cfg, prompt)
	} else {
		merchant, checkout, err = s.Vault.stkPush(ctx, cfg, prompt)
	}
	if err != nil {
		var e *Error
		if !errors.As(err, &e) {
			return err
		}
		s.mu.Lock()
		r := s.retry[id]
		if e.Retryable && r.n < 3 {
			s.retry[id] = retryState{n: r.n + 1, next: time.Now().Add(time.Duration(3<<r.n) * time.Second)}
			s.mu.Unlock()
			return nil
		}
		delete(s.retry, id)
		s.mu.Unlock()
		return s.failPrompt(ctx, t, e)
	}
	s.mu.Lock()
	delete(s.retry, id)
	s.mu.Unlock()
	_, err = s.DB.Exec(ctx, `UPDATE payments_mpesatransaction SET status = 'prompted', merchant_request_id = $2,
		checkout_request_id = $3, updated_at = now() WHERE id = $1 AND status = 'queued'`, id, cut(merchant, 64), cut(checkout, 255))
	return err
}

func (s *Sender) failPrompt(ctx context.Context, t *Tx, e *Error) error {
	tag, err := s.DB.Exec(ctx, `UPDATE payments_mpesatransaction SET status = 'failed', failure_reason = $2, result_code = $3,
		updated_at = now() WHERE id = $1 AND status = 'queued'`, t.ID, cut(e.Message, 255), cut(e.Code, 10))
	if err != nil || tag.RowsAffected() == 0 || t.Purpose != "isp_invoice" {
		return err
	}
	t.FailureReason = cut(e.Message, 255)
	return pgx.BeginFunc(ctx, s.DB, func(q pgx.Tx) error { return invoicePaymentFailed(ctx, q, t) })
}

// ---- reconciling ----------------------------------------------------------------------------------------------

// Reconcile: callbacks can be lost. Ask the provider about prompts quiet for over a minute (each at most every two
// minutes), give up after six hours, and close "I'll pay at the till" requests nobody paid in time.
func (s *Sender) Reconcile(ctx context.Context) error {
	rows, err := s.DB.Query(ctx, `SELECT id::text FROM payments_mpesatransaction WHERE status = 'awaiting' AND created_at < $1
		ORDER BY created_at LIMIT 200`, time.Now().Add(-directWindow))
	if err != nil {
		return err
	}
	unpaid, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range unpaid {
		if err := s.Apply(ctx, id, "no_payment", "", nil, nil); err != nil {
			return err
		}
	}
	rows, err = s.DB.Query(ctx, `SELECT `+txCols+` FROM payments_mpesatransaction WHERE status = 'prompted' AND created_at < $1
		ORDER BY created_at LIMIT 200`, time.Now().Add(-queryAfter))
	if err != nil {
		return err
	}
	var stale []*Tx
	for rows.Next() {
		t, err := scanTx(rows)
		if err != nil {
			rows.Close()
			return err
		}
		stale = append(stale, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	now := time.Now()
	s.mu.Lock()
	for id, at := range s.asked {
		if now.Sub(at) > queryEvery {
			delete(s.asked, id)
		}
	}
	s.mu.Unlock()
	var wg sync.WaitGroup
	slots := make(chan struct{}, parallel)
	for _, t := range stale {
		s.mu.Lock()
		_, recent := s.asked[t.ID]
		if !recent {
			s.asked[t.ID] = now
		}
		s.mu.Unlock()
		if recent {
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := s.reconcile(ctx, t); err != nil && !errors.Is(err, context.Canceled) {
				slog.Warn("reconcile payment", "payment", t.ID, "err", err)
			}
		})
	}
	wg.Wait()
	return nil
}

func (s *Sender) reconcile(ctx context.Context, t *Tx) error {
	if t.Checkout != nil && strings.HasPrefix(*t.Checkout, "SIM-") { // answered on /dev/phone
		if time.Since(t.Created) > 10*time.Minute {
			return s.Apply(ctx, t.ID, "1037", "No answer from the phone.", nil, nil)
		}
		return nil
	}
	code, desc := "", ""
	var meta map[string]any
	if !s.Hold && t.Checkout != nil {
		cfg, err := s.loadConfig(ctx, t)
		if err == nil {
			if t.Gateway == "kopokopo" {
				var attrs map[string]any
				if attrs, err = s.Vault.k2Status(ctx, cfg, *t.Checkout); err == nil {
					code, desc, meta = k2Outcome(attrs)
				}
			} else {
				code, desc, err = s.Vault.stkQuery(ctx, cfg, *t.Checkout)
			}
		}
		var e *Error
		if err != nil && !errors.As(err, &e) {
			return err
		}
		if err != nil { // e.g. "still being processed": no verdict yet
			code = ""
		}
	}
	if code != "" {
		return s.Apply(ctx, t.ID, code, desc, meta, nil)
	}
	if time.Since(t.Created) > giveUpAfter {
		return s.Apply(ctx, t.ID, "timeout", "No answer from the payment provider.", nil, nil)
	}
	return nil
}

// ---- fulfilment ----------------------------------------------------------------------------------------------

// Deliver fulfils paid payments not yet delivered: new ones at once, failed deliveries again every few minutes.
func (p *Payments) Deliver(ctx context.Context) error {
	rows, err := p.DB.Query(ctx, `SELECT id::text FROM payments_mpesatransaction
		WHERE status = 'paid' AND fulfilled_at IS NULL AND (fulfil_error = '' OR updated_at < now() - interval '3 minutes')
		ORDER BY paid_at LIMIT 100`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		p.Fulfil(ctx, id)
	}
	return nil
}
