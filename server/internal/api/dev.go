package api

// GET /health, and the development stand-ins for the hardware in the customer journey (only on a development
// machine, DJANGO_DEBUG):
//
//	/dev/phone     the customer's phone: M-Pesa prompts for demo providers wait here to be answered
//	/dev/hotspot   the MikroTik hotspot: which providers to join, and whether a device is let online
//	/dev/paybill   the phone's "Lipa na M-Pesa → Paybill": a payment to a demo provider's paybill
//	/dev/sms, /dev/mail   what demo providers "sent" (nothing leaves a development machine)

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"syltech/internal/payments"
)

func (s *Server) devRoutes() {
	s.handle("GET /health", public, s.liveness)
	if !s.Cfg.Debug {
		return
	}
	s.handle("GET /dev/providers", public, s.devProviders)
	s.handle("GET /dev/phone", public, s.devPhone)
	s.handle("POST /dev/phone/{id}", public, s.devAnswer)
	s.handle("GET /dev/sms", public, s.devSMS)
	s.handle("GET /dev/hotspot/{slug}", public, s.devHotspot)
	s.handle("POST /dev/paybill", public, s.devPaybill)
	s.handle("GET /dev/mail", public, s.devMail)
}

// liveness: syld answers and the database does (Docker's check and the outside uptime ping). syld keeps its
// cache in memory, so "cache" is always up while syld is.
func (s *Server) liveness(r *Request) (int, any, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	var one int
	db := s.DB.QueryRow(ctx, `SELECT 1`).Scan(&one) == nil
	if !db {
		return 503, map[string]any{"status": "degraded", "database": false, "cache": true}, nil
	}
	return 200, map[string]any{"status": "ok", "database": true, "cache": true}, nil
}

const demoPrefix = "demo-"

func (s *Server) devProviders(r *Request) (int, any, error) {
	rows, err := s.DB.Query(r.Context(), `SELECT i.name, i.slug, array_agg(t.site ORDER BY t.name, t.id)
		FROM tenancy_isp i JOIN routers_router t ON t.isp_id = i.id AND t.mode IN ('hotspot', 'both')
		WHERE i.status = 'active' GROUP BY i.id ORDER BY i.name`)
	if err != nil {
		return 0, nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) {
		var name, slug string
		var sites []string
		err := row.Scan(&name, &slug, &sites)
		return map[string]any{"name": name, "slug": slug, "demo": strings.HasPrefix(slug, demoPrefix), "sites": sites}, err
	})
	if err != nil {
		return 0, nil, err
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a]["demo"].(bool) && !out[b]["demo"].(bool) })
	return 200, out, nil
}

const devPromptCols = `t.id::text, i.name, t.phone, t.amount::text, COALESCE(t.charged_amount, t.amount)::text, t.reference, t.status,
	t.failure_reason, t.created_at`

func scanPrompt(row pgx.Row) (map[string]any, error) {
	var id, provider, phone, amount, charged, ref, status, reason string
	var at time.Time
	if err := row.Scan(&id, &provider, &phone, &amount, &charged, &ref, &status, &reason, &at); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "provider": provider, "phone": phone, "amount": amount, "charged": charged, "reference": ref,
		"status": status, "failure_reason": reason, "created_at": pyISO(at)}, nil
}

func (s *Server) devPhone(r *Request) (int, any, error) {
	rows, err := s.DB.Query(r.Context(), `SELECT `+devPromptCols+` FROM payments_mpesatransaction t JOIN tenancy_isp i ON i.id = t.isp_id
		WHERE i.slug LIKE 'demo-%' AND t.created_at >= now() - interval '30 minutes' ORDER BY t.created_at DESC LIMIT 20`)
	if err != nil {
		return 0, nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) { return scanPrompt(row) })
	return 200, out, err
}

// what the "phone" can answer, as M-Pesa result codes
var devAnswers = map[string][2]string{"pay": {"0", "The service request is processed successfully."},
	"cancel": {"1032", "Request cancelled by user."}, "wrong_pin": {"2001", "The initiator information is invalid."},
	"no_funds": {"1", "The balance is insufficient for the transaction."}}

func randomCode(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"[int(b[i])%32]
	}
	return string(b)
}

func (s *Server) devAnswer(r *Request) (int, any, error) {
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.tx_id", "Input should be a valid UUID")
	}
	var in struct {
		Answer string `json:"answer"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	var charged string
	err := s.DB.QueryRow(ctx, `SELECT COALESCE(t.charged_amount, t.amount)::text FROM payments_mpesatransaction t
		JOIN tenancy_isp i ON i.id = t.isp_id WHERE t.id = $1 AND i.slug LIKE 'demo-%'`, id).Scan(&charged)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, notFound("No such prompt.")
	}
	if err != nil {
		return 0, nil, err
	}
	a, ok := devAnswers[in.Answer]
	if !ok {
		return 0, nil, Fail(400, "bad_request", "Answer with one of: pay, cancel, wrong_pin, no_funds.")
	}
	var meta map[string]any
	if a[0] == "0" {
		meta = map[string]any{"MpesaReceiptNumber": "SIM" + randomCode(7), "Amount": charged}
	}
	if err := s.pay().Apply(ctx, id, a[0], a[1], meta, nil); err != nil {
		return 0, nil, err
	}
	out, err := scanPrompt(s.DB.QueryRow(ctx, `SELECT `+devPromptCols+` FROM payments_mpesatransaction t JOIN tenancy_isp i ON i.id = t.isp_id
		WHERE t.id = $1`, id))
	return 200, out, err
}

func (s *Server) devSMS(r *Request) (int, any, error) {
	rows, err := s.DB.Query(r.Context(), `SELECT m.id, i.name, m."to", m.body, m.purpose, m.created_at FROM sms_message m
		JOIN tenancy_isp i ON i.id = m.isp_id WHERE i.slug LIKE 'demo-%' AND m.status = 'sent' ORDER BY m.id DESC LIMIT 30`)
	if err != nil {
		return 0, nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) {
		var id int64
		var provider, to, body, purpose string
		var at time.Time
		err := row.Scan(&id, &provider, &to, &body, &purpose, &at)
		return map[string]any{"id": id, "provider": provider, "to": to, "body": body, "purpose": purpose, "created_at": pyISO(at)}, err
	})
	return 200, out, err
}

// devHotspot: what the hotspot decides when a device signs in: with a login code (username = password), or by
// MAC for customers made before login codes.
func (s *Server) devHotspot(r *Request) (int, any, error) {
	ctx := r.Context()
	q := r.URL.Query()
	username, password := q.Get("username"), q.Get("password")
	var ispID, name string
	err := s.DB.QueryRow(ctx, `SELECT id::text, name FROM tenancy_isp WHERE slug = $1`, r.PathValue("slug")).Scan(&ispID, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, notFound("No such provider.")
	}
	if err != nil {
		return 0, nil, err
	}
	mac := NormalizeMAC(username)
	if mac == "" && password != username {
		return 200, map[string]any{"provider": name, "allowed": false, "package": "", "expires_at": nil}, nil
	}
	var pkg string
	var expires *time.Time
	var allowed bool
	err = s.DB.QueryRow(ctx, `SELECT COALESCE(p.name, ''), s.expires_at, NOT s.is_disabled AND s.expires_at > now()
		FROM subscribers_subscriber s LEFT JOIN packages_package p ON p.id = s.package_id
		WHERE s.isp_id = $1 AND s.kind = 'hotspot' AND CASE WHEN $2 <> '' THEN s.mac_address = $2 AND s.username = '' ELSE s.username = $3 END
		ORDER BY s.created_at LIMIT 1`, ispID, mac, username).Scan(&pkg, &expires, &allowed)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !allowed) {
		return 200, map[string]any{"provider": name, "allowed": false, "package": "", "expires_at": nil}, nil
	}
	if err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"provider": name, "allowed": true, "package": pkg, "expires_at": pyISO(*expires)}, nil
}

func (s *Server) devPaybill(r *Request) (int, any, error) {
	var in struct {
		Slug, Account, Name string
		Amount              json.Number
	}
	in.Name = "Test Customer"
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	amount, err := strconv.ParseInt(string(in.Amount), 10, 64)
	ctx := r.Context()
	var ispID string
	if err == nil && strings.HasPrefix(in.Slug, demoPrefix) {
		err = s.DB.QueryRow(ctx, `SELECT id::text FROM tenancy_isp WHERE slug = $1`, in.Slug).Scan(&ispID)
	}
	if err != nil || ispID == "" || amount < 1 || amount > 150000 {
		return 0, nil, Fail(400, "bad_request", "Only demo providers, and KES 1 to 150,000.")
	}
	cfg, err := payments.LoadConfig(ctx, s.DB, "mpesa", &ispID)
	if err != nil {
		return 0, nil, err
	}
	if cfg == nil {
		return 0, nil, Fail(400, "c2b_needs_mpesa", "Save your M-Pesa (Daraja) number and keys first.")
	}
	token, err := c2bToken(ctx, s.DB, cfg.ID)
	if err != nil {
		return 0, nil, err
	}
	// a demo provider's number is never registered with Safaricom: it is simply on
	if _, err := s.DB.Exec(ctx, `UPDATE payments_mpesaconfig SET c2b_registered_at = COALESCE(c2b_registered_at, now()) WHERE id = $1`,
		cfg.ID); err != nil {
		return 0, nil, err
	}
	receipt := "SIM" + randomCode(7)
	first, last, _ := strings.Cut(in.Name, " ")
	digits := make([]byte, 8)
	_, _ = rand.Read(digits)
	for i := range digits {
		digits[i] = '0' + digits[i]%10
	}
	if err := s.pay().C2B(ctx, token, map[string]any{"TransactionType": "Pay Bill", "TransID": receipt,
		"TransAmount": strconv.FormatInt(amount, 10), "BusinessShortCode": cfg.Menu, "BillRefNumber": in.Account,
		"MSISDN": "2547" + string(digits), "FirstName": first, "LastName": last}); err != nil {
		return 0, nil, err
	}
	var meta map[string]any
	if err := s.DB.QueryRow(ctx, `SELECT meta FROM payments_mpesatransaction WHERE receipt = $1`, receipt).Scan(&meta); err != nil {
		return 0, nil, err
	}
	needs, _ := meta["needs_customer"].(bool)
	renewed := meta["renewed"]
	if renewed == nil {
		renewed = 0
	}
	credit, _ := meta["credit_after"].(string)
	if credit == "" {
		credit = "0"
	}
	return 200, map[string]any{"receipt": receipt, "paybill": cfg.Menu, "matched": !needs, "renewed": renewed, "credit_after": credit}, nil
}

func (s *Server) devMail(r *Request) (int, any, error) {
	rows, err := s.DB.Query(r.Context(), `SELECT id, "to", subject, text, kind, status, created_at FROM mail_email ORDER BY id DESC LIMIT 30`)
	if err != nil {
		return 0, nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) {
		var id int64
		var to, subject, text, kind, status string
		var at time.Time
		err := row.Scan(&id, &to, &subject, &text, &kind, &status, &at)
		return map[string]any{"id": id, "to": to, "subject": subject, "text": text, "kind": kind, "status": status, "created_at": pyISO(at)}, err
	})
	return 200, out, err
}
