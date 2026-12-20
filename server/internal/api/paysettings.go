package api

// Payment settings, for each ISP (/isp/payments) and for Syltech's own account (/platform/payments): choose a
// gateway (M-Pesa direct or Kopo Kopo), set it up, check the keys, send a test prompt, turn on till/paybill
// payments and test them; the payments list; a paybill payment given to a customer.
//
// Keys are write-only: they go in encrypted with the owner's own data key and never come out; answers only say
// whether each is set, when and by whom. A held server (the test server) never contacts a provider.

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"syltech/internal/messages"
	"syltech/internal/payments"
)

func (s *Server) paySettingsRoutes() {
	for _, side := range []struct {
		base string
		auth authKind
	}{{"/isp/payments", ispAuth}, {"/platform/payments", platAuth}} {
		b, a := side.base, side.auth
		s.handle("GET "+b, a, s.payOverview)
		s.handle("PUT "+b+"/gateway", a, s.chooseGateway)
		s.handle("GET "+b+"/mpesa", a, s.gatewaySettings("mpesa"))
		s.handle("PUT "+b+"/mpesa", a, s.saveMpesa)
		s.handle("GET "+b+"/kopokopo", a, s.gatewaySettings("kopokopo"))
		s.handle("PUT "+b+"/kopokopo", a, s.saveKopoKopo)
		s.handle("POST "+b+"/{gateway}/test-connection", a, s.testConnection)
		s.handle("POST "+b+"/{gateway}/test-payment", a, s.testPayment)
		s.handle("GET "+b+"/transactions", a, s.payTransactions)
		s.handle("GET "+b+"/transactions/{id}", a, s.payTransaction)
		s.handle("POST "+b+"/c2b", a, s.enableC2B)
		s.handle("POST "+b+"/c2b/test", a, s.testC2B)
		s.handle("GET "+b+"/c2b/test", a, s.c2bTestResult)
	}
	s.handle("GET /isp/payments/safaricom-urls", ispAuth, s.safaricomURLs)
	s.handle("POST /isp/payments/transactions/{id}/assign", ispAuth, s.assignPaybillToCustomer)
}

// the owner's row: an ISP's, or Syltech's own (isp_id NULL). Two index conditions, not IS NOT DISTINCT FROM.
const ownerIs = `(isp_id = $1::uuid OR ($1::uuid IS NULL AND isp_id IS NULL))`

type payOwner struct {
	isp  *string // nil: Syltech
	slug string
}

// owner: whose settings these are. edit: only an ISP's owner or admin may change them (Syltech's console has its
// own section rights).
func (s *Server) payOwnerOf(r *Request, edit bool) (payOwner, error) {
	if strings.HasPrefix(apiPath(r), "/platform/") {
		return payOwner{}, nil
	}
	var t *Tenant
	var err error
	if edit {
		t, err = s.tenant(r, owner, admin)
	} else {
		t, err = s.tenant(r)
	}
	if err != nil {
		return payOwner{}, err
	}
	return payOwner{isp: &t.ISP.ID, slug: t.ISP.Slug}, nil
}

var (
	payOnce sync.Once
	payOwn  *payments.Payments
)

// pay: the payments engine (syld's own when it runs the callbacks; else one for these routes).
func (s *Server) pay() *payments.Payments {
	if s.Pay != nil {
		return s.Pay
	}
	payOnce.Do(func() {
		payOwn = &payments.Payments{DB: s.DB, Vault: &payments.Vault{Ring: s.Ring}, Site: s.Cfg.SiteURL, Base: s.Cfg.PublicBase,
			Debug: s.Cfg.Debug, Hold: s.Cfg.Hold}
	})
	payOwn.DB = s.DB
	return payOwn
}

// ---- settings, as both pages read them ---------------------------------------------------------------------

type payConfigOut struct {
	Configured      bool            `json:"configured"`
	Ready           bool            `json:"ready"`
	Environment     string          `json:"environment"`
	Fields          map[string]any  `json:"fields"`
	Secrets         map[string]bool `json:"secrets"`
	SecretsSetAt    *Time           `json:"secrets_set_at"`
	SecretsSetBy    string          `json:"secrets_set_by"`
	LastTestAt      *Time           `json:"last_test_at"`
	LastTestOK      *bool           `json:"last_test_ok"`
	LastTestMessage string          `json:"last_test_message"`
	CallbackReady   bool            `json:"callback_ready"`
	C2BRegisteredAt *Time           `json:"c2b_registered_at"`
	DirectReady     bool            `json:"direct_ready"`
	C2BError        string          `json:"c2b_error"`
}

var gatewaySecrets = map[string][]string{"mpesa": {"consumer_key", "consumer_secret", "passkey"},
	"kopokopo": {"client_id", "client_secret", "api_key"}}

var secretLabels = map[string]string{"consumer_key": "consumer key", "consumer_secret": "consumer secret", "passkey": "passkey",
	"client_id": "client ID", "client_secret": "client secret", "api_key": "API key"}

// callbackReady: providers can reach this server (an https address that isn't the placeholder).
func (s *Server) callbackReady() bool {
	b := s.Cfg.PublicBase
	return strings.HasPrefix(b, "https://") && !strings.HasSuffix(b, ".invalid")
}

const setBy = `COALESCE((SELECT COALESCE(NULLIF(u.full_name, ''), u.email) FROM accounts_user u WHERE u.id = c.secrets_set_by_id), '')`

func (s *Server) payConfig(ctx context.Context, q querier, gateway string, isp *string) (*payConfigOut, error) {
	out := &payConfigOut{Environment: "sandbox", Fields: map[string]any{}, Secrets: map[string]bool{}, CallbackReady: s.callbackReady()}
	var set [3]bool
	var setAt, testAt, regAt *time.Time
	var err error
	if gateway == "kopokopo" {
		var till string
		err = q.QueryRow(ctx, `SELECT c.environment, `+payments.K2ReadySQL+`, c.till_number, c.client_id_enc <> '', c.client_secret_enc <> '',
				c.api_key_enc <> '', c.secrets_set_at, `+setBy+`, c.last_test_at, c.last_test_ok, c.last_test_message
			FROM payments_kopokopoconfig c WHERE `+ownerIs, isp).
			Scan(&out.Environment, &out.Ready, &till, &set[0], &set[1], &set[2], &setAt, &out.SecretsSetBy, &testAt, &out.LastTestOK,
				&out.LastTestMessage)
		out.Fields["till_number"] = till
	} else {
		var kind, short, till, c2b, label string
		var prompts, direct bool
		err = q.QueryRow(ctx, `SELECT c.environment, `+payments.MpesaPromptsSQL+`, `+payments.MpesaDirectSQL+`, c.kind, c.shortcode,
				c.till_number, c.c2b_shortcode, c.account_label, c.use_prompts, c.use_direct, c.consumer_key_enc <> '',
				c.consumer_secret_enc <> '', c.passkey_enc <> '', c.secrets_set_at, `+setBy+`, c.last_test_at, c.last_test_ok,
				c.last_test_message, c.c2b_registered_at, c.c2b_error
			FROM payments_mpesaconfig c WHERE `+ownerIs, isp).
			Scan(&out.Environment, &out.Ready, &out.DirectReady, &kind, &short, &till, &c2b, &label, &prompts, &direct, &set[0], &set[1],
				&set[2], &setAt, &out.SecretsSetBy, &testAt, &out.LastTestOK, &out.LastTestMessage, &regAt, &out.C2BError)
		out.Fields = map[string]any{"kind": kind, "shortcode": short, "till_number": till, "c2b_shortcode": c2b,
			"account_label": label, "use_prompts": prompts, "use_direct": direct}
	}
	for i, n := range gatewaySecrets[gateway] {
		out.Secrets[n] = set[i]
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return &payConfigOut{Environment: "sandbox", Fields: map[string]any{}, Secrets: out.Secrets, CallbackReady: out.CallbackReady}, nil
	}
	if err != nil {
		return nil, err
	}
	out.Configured = true
	out.SecretsSetAt, out.LastTestAt, out.C2BRegisteredAt = timePtr(setAt), timePtr(testAt), timePtr(regAt)
	return out, nil
}

// keysSet: the gateway can log in (M-Pesa: the Daraja keys and a number; Kopo Kopo: everything).
func keysSet(gateway string, c *payConfigOut) bool {
	if !c.Configured {
		return false
	}
	if gateway == "kopokopo" {
		return c.Ready
	}
	return c.Ready || (c.Secrets["consumer_key"] && c.Secrets["consumer_secret"])
}

// profileGateway: the owner's chosen gateway (the profile is made on first look, as Django did).
func profileGateway(ctx context.Context, q querier, isp *string) (string, error) {
	var g string
	err := q.QueryRow(ctx, `WITH made AS (
			INSERT INTO payments_paymentprofile (created_at, updated_at, gateway, isp_id)
			SELECT now(), now(), 'mpesa', $1::uuid WHERE NOT EXISTS (SELECT 1 FROM payments_paymentprofile WHERE `+ownerIs+`)
			ON CONFLICT DO NOTHING RETURNING gateway)
		SELECT gateway FROM made UNION ALL (SELECT gateway FROM payments_paymentprofile WHERE `+ownerIs+`) LIMIT 1`, isp).Scan(&g)
	if errors.Is(err, pgx.ErrNoRows) {
		return "mpesa", nil
	}
	return g, err
}

func (s *Server) overviewOf(ctx context.Context, isp *string) (map[string]any, error) {
	g, err := profileGateway(ctx, s.DB, isp)
	if err != nil {
		return nil, err
	}
	modes := map[string]any{}
	for _, gw := range []string{"mpesa", "kopokopo"} {
		m, err := payments.Mode(ctx, s.DB, s.Cfg.Debug, gw)
		if err != nil {
			return nil, err
		}
		mode := "prod"
		if m.Test() {
			mode = "dev"
		}
		modes[gw] = map[string]any{"mode": mode, "charge": m.Charge() / 100}
	}
	mp, err := s.payConfig(ctx, s.DB, "mpesa", isp)
	if err != nil {
		return nil, err
	}
	k2, err := s.payConfig(ctx, s.DB, "kopokopo", isp)
	if err != nil {
		return nil, err
	}
	return map[string]any{"gateway": g, "modes": modes, "mpesa": mp, "kopokopo": k2}, nil
}

func (s *Server) payOverview(r *Request) (int, any, error) {
	o, err := s.payOwnerOf(r, false)
	if err != nil {
		return 0, nil, err
	}
	out, err := s.overviewOf(r.Context(), o.isp)
	return 200, out, err
}

func (s *Server) gatewaySettings(gateway string) handler {
	return func(r *Request) (int, any, error) {
		o, err := s.payOwnerOf(r, false)
		if err != nil {
			return 0, nil, err
		}
		out, err := s.payConfig(r.Context(), s.DB, gateway, o.isp)
		return 200, out, err
	}
}

var gatewayChoices = []string{"mpesa", "kopokopo"}

func (s *Server) chooseGateway(r *Request) (int, any, error) {
	f, err := r.form(4 << 10)
	if err != nil {
		return 0, nil, err
	}
	gateway := f.choice("gateway", "", gatewayChoices)
	if _, ok := f.raw["gateway"]; !ok {
		f.errors["gateway"] = "Field required"
	}
	if err := f.done(); err != nil {
		return 0, nil, err
	}
	o, err := s.payOwnerOf(r, true)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	cfg, err := s.payConfig(ctx, s.DB, gateway, o.isp)
	if err != nil {
		return 0, nil, err
	}
	if !keysSet(gateway, cfg) {
		return 0, nil, Fail(400, "gateway_not_ready", "Set this gateway up before using it for payments.")
	}
	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := s.selectGateway(r, tx, o.isp, gateway); err != nil {
			return err
		}
		return s.forgetPayWays(ctx, tx, o)
	}); err != nil {
		return 0, nil, err
	}
	out, err := s.overviewOf(ctx, o.isp)
	return 200, out, err
}

// selectGateway records the choice and its audit record.
func (s *Server) selectGateway(r *Request, tx pgx.Tx, isp *string, gateway string) error {
	ctx := r.Context()
	var id int64
	err := tx.QueryRow(ctx, `UPDATE payments_paymentprofile SET gateway = $2, updated_at = now() WHERE `+ownerIs+` RETURNING id`,
		isp, gateway).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `INSERT INTO payments_paymentprofile (created_at, updated_at, gateway, isp_id)
			VALUES (now(), now(), $2, $1::uuid) RETURNING id`, isp, gateway).Scan(&id)
	}
	if err != nil {
		return err
	}
	return s.auditIn(r, tx, "payments.gateway_selected", isp, "PaymentProfile", strconv.FormatInt(id, 10), "",
		map[string]any{"gateway": gateway})
}

// forgetPayWays: whether an ISP shows in the public search, and whether its hotspot page takes M-Pesa, depend on
// these settings: drop those cached answers when the change commits.
func (s *Server) forgetPayWays(ctx context.Context, tx pgx.Tx, o payOwner) error {
	if _, err := tx.Exec(ctx, `SELECT pg_notify('syld_forget', 'near')`); err != nil {
		return err
	}
	if o.isp == nil {
		return nil
	}
	_, err := tx.Exec(ctx, `SELECT pg_notify('syld_forget', $1)`, "portal:"+o.slug)
	return err
}

// ---- saving ------------------------------------------------------------------------------------------------

var (
	digitsOrEmpty = regexp.MustCompile(`^(\d{4,10})?$`)
	labelChars    = regexp.MustCompile(`^[A-Za-z0-9 _-]*$`)
	k2Till        = regexp.MustCompile(`^[Kk]?\d{4,12}$`)
)

// matching: a string (default "") that must match the pattern, at most max characters.
func (f *form) matching(k string, re *regexp.Regexp, max int) string {
	x := f.text(k, 0, max, ptr(""))
	if _, bad := f.errors[k]; !bad && !re.MatchString(x) {
		f.errors[k] = "String should match pattern '" + re.String() + "'"
	}
	return x
}

// secret: a key typed in; absent, null or blank keeps the stored one ("").
func (f *form) secret(k string) string {
	v, ok := f.value(k)
	if !ok {
		return ""
	}
	var x string
	if json.Unmarshal(v, &x) != nil {
		f.errors[k] = "Input should be a valid string"
		return ""
	}
	x = strings.TrimSpace(x)
	switch n := utf8.RuneCountInString(x); {
	case x == "":
	case n < 8:
		f.errors[k] = "String should have at least 8 characters"
	case n > 300:
		f.errors[k] = "String should have at most 300 characters"
	}
	return x
}

func (f *form) environment() string {
	return f.choice("environment", "sandbox", []string{"sandbox", "production"})
}

type gatewayIn struct {
	gateway string
	env     string
	fields  map[string]any    // what is stored as typed (audited)
	order   []string          // the fields, in Django's order
	secrets map[string]string // only those typed in
	prompts bool              // M-Pesa: prompts on (the passkey is needed)
}

func (s *Server) saveMpesa(r *Request) (int, any, error) {
	f, err := r.form(16 << 10)
	if err != nil {
		return 0, nil, err
	}
	in := gatewayIn{gateway: "mpesa", env: f.environment(), secrets: map[string]string{}}
	kind := f.choice("kind", "paybill", []string{"paybill", "till"})
	short := f.matching("shortcode", digitsOrEmpty, 1<<20)
	prompts := f.flag("use_prompts", ptr(true))
	direct := f.flag("use_direct", ptr(false))
	till := f.matching("till_number", digitsOrEmpty, 1<<20)
	c2b := f.matching("c2b_shortcode", digitsOrEmpty, 1<<20)
	label := f.matching("account_label", labelChars, 12)
	for _, n := range gatewaySecrets["mpesa"] {
		if v := f.secret(n); v != "" {
			in.secrets[n] = v
		}
	}
	if err := f.done("environment", "kind", "shortcode", "use_prompts", "use_direct", "till_number", "c2b_shortcode",
		"account_label", "consumer_key", "consumer_secret", "passkey"); err != nil {
		return 0, nil, err
	}
	switch {
	case kind == "till" && till == "":
		return 0, nil, invalid("non_field", "Enter the till number customers pay to.")
	case kind == "till" && short == "":
		short = till // one till: its store number is usually the till itself
	}
	if short == "" {
		return 0, nil, invalid("non_field", "Enter your paybill number.")
	}
	if !prompts && !direct {
		return 0, nil, invalid("non_field", "Choose at least one way for customers to pay.")
	}
	in.prompts = prompts
	in.fields = map[string]any{"environment": in.env, "kind": kind, "shortcode": short, "use_prompts": prompts, "use_direct": direct,
		"till_number": till, "c2b_shortcode": c2b, "account_label": label}
	return s.saveGateway(r, in)
}

func (s *Server) saveKopoKopo(r *Request) (int, any, error) {
	f, err := r.form(16 << 10)
	if err != nil {
		return 0, nil, err
	}
	in := gatewayIn{gateway: "kopokopo", env: f.environment(), secrets: map[string]string{}, prompts: true}
	var till string
	if _, ok := f.raw["till_number"]; !ok {
		f.errors["till_number"] = "Field required"
	} else {
		till = strings.ToUpper(f.matching("till_number", k2Till, 1<<20))
	}
	for _, n := range gatewaySecrets["kopokopo"] {
		if v := f.secret(n); v != "" {
			in.secrets[n] = v
		}
	}
	if err := f.done("environment", "till_number", "client_id", "client_secret", "api_key"); err != nil {
		return 0, nil, err
	}
	in.fields = map[string]any{"environment": in.env, "till_number": till}
	return s.saveGateway(r, in)
}

// saveGateway: create or update a gateway's settings in one transaction (the row locked, the keys encrypted with
// the owner's own data key, the audit record); the first gateway set up becomes the one used.
func (s *Server) saveGateway(r *Request, in gatewayIn) (int, any, error) {
	o, err := s.payOwnerOf(r, true)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	table := "payments_mpesaconfig"
	if in.gateway == "kopokopo" {
		table = "payments_kopokopoconfig"
	}
	names := gatewaySecrets[in.gateway]
	enc := map[string]string{}
	for n, v := range in.secrets {
		e, err := s.Ring.Encrypt(ctx, o.isp, v)
		if err != nil {
			return 0, nil, err
		}
		enc[n] = e
	}
	var out *payConfigOut
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var id, env, menu string
		var has [3]bool
		// both tables have the same shape for what's read here (Kopo Kopo has no menu number)
		var lockSQL string
		if in.gateway == "kopokopo" {
			lockSQL = `SELECT id::text, environment, client_id_enc <> '', client_secret_enc <> '', api_key_enc <> '', ''
				FROM payments_kopokopoconfig WHERE ` + ownerIs + ` FOR UPDATE`
		} else {
			lockSQL = `SELECT id::text, environment, consumer_key_enc <> '', consumer_secret_enc <> '', passkey_enc <> '',
				COALESCE(NULLIF(c2b_shortcode, ''), CASE WHEN kind = 'till' THEN till_number ELSE shortcode END)
				FROM payments_mpesaconfig WHERE ` + ownerIs + ` FOR UPDATE`
		}
		err := tx.QueryRow(ctx, lockSQL, o.isp).Scan(&id, &env, &has[0], &has[1], &has[2], &menu)
		creating := errors.Is(err, pgx.ErrNoRows)
		if err != nil && !creating {
			return err
		}
		envChanged := !creating && env != in.env
		var missing []string
		for i, n := range names {
			if n == "passkey" && !in.prompts { // till/paybill only: no prompts, so no passkey
				continue
			}
			if _, typed := in.secrets[n]; !typed && (creating || envChanged || !has[i]) {
				missing = append(missing, n)
			}
		}
		if len(missing) > 0 {
			msg := "Enter the "
			if envChanged {
				msg = "Switching between sandbox and live needs that environment's keys. " + msg
			}
			labels := make([]string, len(missing))
			fields := map[string]string{}
			for i, m := range missing {
				labels[i] = secretLabels[m]
				fields[m] = "Required."
			}
			return Fail(400, "validation_error", msg+strings.Join(labels, ", ")+".").With(map[string]any{"fields": fields})
		}
		if creating {
			insert := `INSERT INTO payments_kopokopoconfig (id, created_at, updated_at, isp_id, environment, secrets_version,
					last_test_message, till_number, client_id_enc, client_secret_enc, api_key_enc)
				VALUES (gen_random_uuid(), now(), now(), $1::uuid, $2, 0, '', '', '', '', '') RETURNING id::text`
			if in.gateway == "mpesa" {
				insert = `INSERT INTO payments_mpesaconfig (id, created_at, updated_at, isp_id, environment, secrets_version,
						last_test_message, till_number, consumer_key_enc, consumer_secret_enc, passkey_enc, kind, shortcode, account_label,
						c2b_error, use_direct, use_prompts, c2b_shortcode)
					VALUES (gen_random_uuid(), now(), now(), $1::uuid, $2, 0, '', '', '', '', '', 'paybill', '', '', '', false, true, '')
					RETURNING id::text`
			}
			if err := tx.QueryRow(ctx, insert, o.isp, in.env).Scan(&id); err != nil {
				return err
			}
		}
		if in.gateway == "mpesa" {
			till := in.fields["till_number"].(string)
			if in.fields["kind"] == "paybill" {
				till = ""
			}
			// a new number (or the other environment): Safaricom knows the old one, so register again
			if _, err := tx.Exec(ctx, `UPDATE payments_mpesaconfig SET environment = $2, kind = $3::text, shortcode = $4::text,
					use_prompts = $5, use_direct = $6, till_number = $7::text, c2b_shortcode = $8::text, account_label = $9, updated_at = now(),
					c2b_registered_at = CASE WHEN $10 AND (COALESCE(NULLIF($8::text, ''), CASE WHEN $3::text = 'till' THEN $7::text ELSE $4::text END)
						<> $11::text OR $12) THEN NULL ELSE c2b_registered_at END,
					c2b_error = CASE WHEN $10 AND (COALESCE(NULLIF($8::text, ''), CASE WHEN $3::text = 'till' THEN $7::text ELSE $4::text END)
						<> $11::text OR $12) THEN '' ELSE c2b_error END
				WHERE id = $1`, id, in.env, in.fields["kind"], in.fields["shortcode"], in.fields["use_prompts"], in.fields["use_direct"],
				till, in.fields["c2b_shortcode"], in.fields["account_label"], !creating, menu, envChanged); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `UPDATE payments_kopokopoconfig SET environment = $2, till_number = $3, updated_at = now()
			WHERE id = $1`, id, in.env, in.fields["till_number"]); err != nil {
			return err
		}
		if len(enc) > 0 || envChanged {
			// sandbox keys don't work live (and the other way): never kept across a switch
			var vals [3]*string
			for i, n := range names {
				if e, ok := enc[n]; ok {
					vals[i] = &e
				} else if envChanged {
					vals[i] = ptr("")
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE `+table+` SET `+encCols(names)[0]+` = COALESCE($2, `+encCols(names)[0]+`),
					`+encCols(names)[1]+` = COALESCE($3, `+encCols(names)[1]+`), `+encCols(names)[2]+` = COALESCE($4, `+encCols(names)[2]+`),
					secrets_version = secrets_version + 1, secrets_set_at = now(), secrets_set_by_id = $5,
					last_test_at = NULL, last_test_ok = NULL, last_test_message = ''
				WHERE id = $1`, id, vals[0], vals[1], vals[2], r.User.ID); err != nil {
				return err
			}
		}
		changed := make([]string, 0, len(in.secrets))
		for n := range in.secrets {
			changed = append(changed, n)
		}
		sort.Strings(changed)
		payload := map[string]any{"secrets_changed": changed}
		for k, v := range in.fields {
			payload[k] = v
		}
		target := "MpesaConfig"
		if in.gateway == "kopokopo" {
			target = "KopoKopoConfig"
		}
		if err := s.auditIn(r, tx, in.gateway+".settings_saved", o.isp, target, id, "", payload); err != nil {
			return err
		}
		if creating {
			other := "payments_kopokopoconfig"
			if in.gateway == "kopokopo" {
				other = "payments_mpesaconfig"
			}
			var alone bool
			if err := tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM `+other+` WHERE `+ownerIs+`)`, o.isp).Scan(&alone); err != nil {
				return err
			}
			if alone { // the first gateway set up becomes the one used
				if err := s.selectGateway(r, tx, o.isp, in.gateway); err != nil {
					return err
				}
			}
		}
		if err := s.forgetPayWays(ctx, tx, o); err != nil {
			return err
		}
		out, err = s.payConfig(ctx, tx, in.gateway, o.isp)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return 200, out, nil
}

func encCols(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = n + "_enc"
	}
	return out
}

// ---- checking with the provider ----------------------------------------------------------------------------

func gatewayPath(r *Request) (string, error) {
	g := r.PathValue("gateway")
	if !contains(gatewayChoices, g) {
		return "", invalid("path.gateway", "Input should be 'mpesa' or 'kopokopo'")
	}
	return g, nil
}

func (s *Server) testConnection(r *Request) (int, any, error) {
	gateway, err := gatewayPath(r)
	if err != nil {
		return 0, nil, err
	}
	o, err := s.payOwnerOf(r, true)
	if err != nil {
		return 0, nil, err
	}
	who := "platform"
	if o.isp != nil {
		who = *o.isp
	}
	if err := r.limit("pay-conn", who, 10, 10*time.Minute); err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	cur, err := s.payConfig(ctx, s.DB, gateway, o.isp)
	if err != nil {
		return 0, nil, err
	}
	if !keysSet(gateway, cur) {
		return 0, nil, Fail(400, "payments_not_configured", "Finish this gateway's settings first.")
	}
	cfg, err := payments.LoadConfig(ctx, s.DB, gateway, o.isp)
	if err != nil || cfg == nil {
		return 0, nil, err
	}
	ok, msg := true, "Safaricom accepted the keys."
	if gateway == "kopokopo" {
		msg = "Kopo Kopo accepted the keys."
	}
	if err := s.pay().Vault.Check(ctx, cfg, s.Cfg.Hold); err != nil {
		var e *payments.Error
		if !errors.As(err, &e) {
			return 0, nil, err
		}
		ok, msg = false, e.Message
	}
	table, target := "payments_mpesaconfig", "MpesaConfig"
	if gateway == "kopokopo" {
		table, target = "payments_kopokopoconfig", "KopoKopoConfig"
	}
	var out *payConfigOut
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE `+table+` SET last_test_at = now(), last_test_ok = $2, last_test_message = $3 WHERE id = $1`,
			cfg.ID, ok, cut(msg, 255)); err != nil {
			return err
		}
		if err := s.auditIn(r, tx, gateway+".connection_tested", o.isp, target, cfg.ID, "", map[string]any{"ok": ok}); err != nil {
			return err
		}
		out, err = s.payConfig(ctx, tx, gateway, o.isp)
		return err
	})
	return 200, out, err
}

// ---- payments -------------------------------------------------------------------------------------------------

type payTxOut struct {
	ID            string  `json:"id"`
	Gateway       string  `json:"gateway"`
	Purpose       string  `json:"purpose"`
	Phone         string  `json:"phone"`
	Amount        string  `json:"amount"`
	Charged       *string `json:"charged_amount"`
	TestMode      bool    `json:"test_mode"`
	Status        string  `json:"status"`
	Receipt       *string `json:"receipt"`
	FailureReason string  `json:"failure_reason"`
	CreatedAt     Time    `json:"created_at"`
	PaidAt        *Time   `json:"paid_at"`
}

const payTxCols = `t.id::text, t.gateway, t.purpose, t.phone, t.amount::text, t.charged_amount::text, t.test_mode, t.status, t.receipt,
	t.failure_reason, t.created_at, t.paid_at`

func scanPayTx(row pgx.Row, extra ...any) (*payTxOut, error) {
	t := &payTxOut{}
	var created time.Time
	var paid *time.Time
	if err := row.Scan(append([]any{&t.ID, &t.Gateway, &t.Purpose, &t.Phone, &t.Amount, &t.Charged, &t.TestMode, &t.Status, &t.Receipt,
		&t.FailureReason, &created, &paid}, extra...)...); err != nil {
		return nil, err
	}
	t.CreatedAt, t.PaidAt = Time(created), timePtr(paid)
	return t, nil
}

func (s *Server) testPayment(r *Request) (int, any, error) {
	gateway, err := gatewayPath(r)
	if err != nil {
		return 0, nil, err
	}
	f, err := r.form(4 << 10)
	if err != nil {
		return 0, nil, err
	}
	phone := ""
	if _, ok := f.raw["phone"]; !ok {
		f.errors["phone"] = "Field required"
	} else if raw := f.text("phone", 0, 20, nil); f.errors["phone"] == "" {
		if phone = payments.NormalizePhone(raw); phone == "" {
			f.errors["phone"] = "Enter a Safaricom number, e.g. 0712 345 678."
		}
	}
	amount, typed := int64(100), "1"
	if v, ok := f.raw["amount"]; ok {
		typed = strings.Trim(strings.TrimSpace(string(v)), `"`)
		c, e := decimalIn("amount", v, 12, 2, 0)
		switch {
		case e != nil && strings.Contains(e.Message, "greater than"):
			f.errors["amount"] = "Input should be greater than or equal to 1"
		case e != nil:
			f.errors["amount"] = e.Message
		case c == nil:
			f.errors["amount"] = "Input should be a valid decimal"
		case *c < 100:
			f.errors["amount"] = "Input should be greater than or equal to 1"
		case *c > 1000:
			f.errors["amount"] = "Input should be less than or equal to 10"
		default:
			amount = *c
		}
	}
	if err := f.done("phone", "amount"); err != nil {
		return 0, nil, err
	}
	o, err := s.payOwnerOf(r, true)
	if err != nil {
		return 0, nil, err
	}
	if err := r.limit("pay-test", r.User.ID, 5, 10*time.Minute); err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	cur, err := s.payConfig(ctx, s.DB, gateway, o.isp)
	if err != nil {
		return 0, nil, err
	}
	if !keysSet(gateway, cur) {
		return 0, nil, Fail(400, "payments_not_configured", "Finish this gateway's settings first.")
	}
	started, err := payments.RequestTest(ctx, s.DB, s.Cfg.Debug, o.isp, gateway, phone, amount, &r.User.ID)
	if err != nil {
		return 0, nil, paymentError(err)
	}
	t, err := scanPayTx(s.DB.QueryRow(ctx, `SELECT `+payTxCols+` FROM payments_mpesatransaction t WHERE t.id = $1`, started.ID))
	if err != nil {
		return 0, nil, err
	}
	// the amounts as typed (Django answered with what it was given, not what it stored)
	t.Amount = strings.TrimSpace(typed)
	t.Charged = &t.Amount
	if started.TestMode {
		t.Charged = &started.Charged
	}
	return 202, t, nil
}

func (s *Server) payTransaction(r *Request) (int, any, error) {
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.tx_id", "Input should be a valid UUID")
	}
	o, err := s.payOwnerOf(r, false)
	if err != nil {
		return 0, nil, err
	}
	t, err := scanPayTx(s.DB.QueryRow(r.Context(), `SELECT `+payTxCols+` FROM payments_mpesatransaction t WHERE t.id = $2
		AND (t.isp_id = $1::uuid OR ($1::uuid IS NULL AND t.isp_id IS NULL))`, o.isp, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, notFound("Payment not found.")
	}
	return 200, t, err
}

type payTxRow struct {
	*payTxOut
	Reference   string         `json:"reference"`
	Customer    map[string]any `json:"customer"`
	Package     string         `json:"package"`
	FulfilError string         `json:"fulfil_error"`
	Paybill     map[string]any `json:"paybill"`
}

var payStatuses = []string{"queued", "prompted", "paid", "failed"}

// payTransactions: the payments list with this month's summary. Two statements: the summary and the page (with its
// count, customers and packages joined in).
func (s *Server) payTransactions(r *Request) (int, any, error) {
	q := r.URL.Query()
	errs := map[string]string{}
	status, purpose := q.Get("status"), q.Get("purpose")
	if status != "" && !contains(payStatuses, status) {
		errs["status"] = "Input should be " + quoteList(payStatuses)
	}
	purposes := []string{"test", "isp_invoice", "subscriber", "c2b"}
	if purpose != "" && !contains(purposes, purpose) {
		errs["purpose"] = "Input should be " + quoteList(purposes)
	}
	term := q.Get("q")
	if utf8.RuneCountInString(term) > 40 {
		errs["q"] = "String should have at most 40 characters"
	}
	needs := false
	if v := q.Get("needs_customer"); v != "" {
		b, ok := laxBool(json.RawMessage(strconv.Quote(v)))
		if !ok {
			errs["needs_customer"] = "Input should be a valid boolean, unable to interpret input"
		}
		needs = b
	}
	page, err := r.queryInt("page", 1, 1, 1<<30)
	if err != nil {
		mergeFields(errs, err)
	}
	size, err := r.queryInt("page_size", 50, 1, 100)
	if err != nil {
		mergeFields(errs, err)
	}
	if len(errs) > 0 {
		return 0, nil, fieldErrors(errs, "status", "purpose", "q", "needs_customer", "page", "page_size")
	}
	o, err := s.payOwnerOf(r, false)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	now := time.Now().In(messages.Nairobi)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, messages.Nairobi)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, messages.Nairobi)
	var todayAmt, monthAmt *string
	var todayN, monthN, failedToday, waiting, undelivered, needing int64
	if err := s.DB.QueryRow(ctx, `SELECT sum(amount) FILTER (WHERE status = 'paid' AND paid_at >= $3)::text,
			count(*) FILTER (WHERE status = 'paid' AND paid_at >= $3), sum(amount) FILTER (WHERE status = 'paid')::text,
			count(*) FILTER (WHERE status = 'paid'), count(*) FILTER (WHERE status = 'failed' AND created_at >= $3),
			count(*) FILTER (WHERE status IN ('queued', 'prompted')),
			count(*) FILTER (WHERE status = 'paid' AND fulfilled_at IS NULL AND fulfil_error <> ''),
			(SELECT count(*) FROM payments_mpesatransaction n WHERE (n.isp_id = $1::uuid OR ($1::uuid IS NULL AND n.isp_id IS NULL))
				AND n.status = 'paid' AND n.purpose = 'c2b' AND n.meta @> '{"needs_customer": true}')
		FROM payments_mpesatransaction WHERE `+ownerIs+` AND status <> 'merged' AND created_at >= $2`, o.isp, month, today).
		Scan(&todayAmt, &todayN, &monthAmt, &monthN, &failedToday, &waiting, &undelivered, &needing); err != nil {
		return 0, nil, err
	}
	amountOr0 := func(v *string) any {
		if v == nil {
			return 0
		}
		return *v
	}
	phone := payments.NormalizePhone(strings.TrimSpace(term))
	if phone == "" {
		phone = strings.TrimSpace(term)
	}
	rows, err := s.DB.Query(ctx, `SELECT `+payTxCols+`, t.reference, t.fulfil_error, t.meta, count(*) OVER (),
			sub.id::text, COALESCE(NULLIF(sub.full_name, ''), NULLIF(sub.username, ''), sub.mac_address), sub.kind, COALESCE(p.name, '')
		FROM payments_mpesatransaction t
		LEFT JOIN subscribers_subscriber sub ON t.meta ? 'subscriber_id' AND sub.id::text = t.meta->>'subscriber_id'
		LEFT JOIN packages_package p ON t.meta ? 'package_id' AND p.id::text = t.meta->>'package_id'
		WHERE (t.isp_id = $1::uuid OR ($1::uuid IS NULL AND t.isp_id IS NULL)) AND t.status <> 'merged'
			AND ($2 = '' OR t.status = $2) AND ($3 = '' OR t.purpose = $3)
			AND (NOT $4 OR (t.purpose = 'c2b' AND t.meta @> '{"needs_customer": true}'))
			AND ($5 = '' OR upper(t.receipt) = upper($5) OR t.phone = $6 OR t.reference ILIKE $7 OR (t.meta->>'payer') ILIKE $7)
		ORDER BY t.created_at DESC, t.id DESC LIMIT $8 OFFSET $9`,
		o.isp, status, purpose, needs, strings.TrimSpace(term), phone, "%"+likeEscape(strings.TrimSpace(term))+"%", size, (page-1)*size)
	if err != nil {
		return 0, nil, err
	}
	items := []payTxRow{}
	total := int64(0)
	for rows.Next() {
		var row payTxRow
		var meta map[string]any
		var subID, subName, subKind *string
		var pkg string
		t, err := scanPayTx(rows, &row.Reference, &row.FulfilError, &meta, &total, &subID, &subName, &subKind, &pkg)
		if err != nil {
			rows.Close()
			return 0, nil, err
		}
		row.payTxOut, row.Package = t, pkg
		if subID != nil {
			row.Customer = map[string]any{"id": *subID, "name": deref(subName), "kind": deref(subKind)}
		}
		if t.Purpose == "c2b" {
			row.Paybill = map[string]any{}
			for _, k := range []string{"account", "payer", "needs_customer", "renewed", "credit_after"} {
				row.Paybill[k] = meta[k]
			}
		}
		items = append(items, row)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	if len(items) == 0 && page > 1 { // past the end: the count still says how many there are
		if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM payments_mpesatransaction t
			WHERE (t.isp_id = $1::uuid OR ($1::uuid IS NULL AND t.isp_id IS NULL)) AND t.status <> 'merged'
				AND ($2 = '' OR t.status = $2) AND ($3 = '' OR t.purpose = $3)
				AND (NOT $4 OR (t.purpose = 'c2b' AND t.meta @> '{"needs_customer": true}'))
				AND ($5 = '' OR upper(t.receipt) = upper($5) OR t.phone = $6 OR t.reference ILIKE $7 OR (t.meta->>'payer') ILIKE $7)`,
			o.isp, status, purpose, needs, strings.TrimSpace(term), phone, "%"+likeEscape(strings.TrimSpace(term))+"%").Scan(&total); err != nil {
			return 0, nil, err
		}
	}
	return 200, map[string]any{"items": items, "total": total, "page": page, "page_size": size,
		"summary": map[string]any{"today_amount": amountOr0(todayAmt), "today_count": todayN, "month_amount": amountOr0(monthAmt),
			"month_count": monthN, "failed_today": failedToday, "waiting": waiting, "undelivered": undelivered, "needs_customer": needing}}, nil
}

// mergeFields adds a 422's field messages to errs.
func mergeFields(errs map[string]string, err error) {
	var e *Error
	if errors.As(err, &e) {
		if f, ok := e.Details["fields"].(map[string]string); ok {
			for k, v := range f {
				errs[k] = v
			}
		}
	}
}

// ---- till / paybill payments (no prompt) ---------------------------------------------------------------------

const sandboxC2BOffline = "Sandbox: Safaricom didn't answer, so test payments come from Syltech. Safaricom said: "

func (s *Server) c2bURLs(token string) (string, string) {
	base := strings.TrimRight(s.Cfg.PublicBase, "/")
	return base + "/api/v1/pay/c2b/" + token + "/confirm", base + "/api/v1/pay/c2b/" + token + "/validate"
}

// c2bToken: the secret part of the confirmation address (made once, kept).
func c2bToken(ctx context.Context, q querier, id string) (string, error) {
	var t string
	err := q.QueryRow(ctx, `UPDATE payments_mpesaconfig SET c2b_token = COALESCE(c2b_token, $2) WHERE id = $1 RETURNING c2b_token`,
		id, payments.NewToken()).Scan(&t)
	return t, err
}

func (s *Server) enableC2B(r *Request) (int, any, error) {
	o, err := s.payOwnerOf(r, true)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	cfg, err := payments.LoadConfig(ctx, s.DB, "mpesa", o.isp)
	if err != nil {
		return 0, nil, err
	}
	var keys bool
	if cfg != nil {
		if err := s.DB.QueryRow(ctx, `SELECT `+payments.MpesaNumberSQL+` AND `+payments.MpesaKeysSQL+` FROM payments_mpesaconfig WHERE id = $1`,
			cfg.ID).Scan(&keys); err != nil {
			return 0, nil, err
		}
	}
	if !keys {
		return 0, nil, Fail(400, "c2b_needs_mpesa", "Save your M-Pesa (Daraja) number and keys first.")
	}
	token, err := c2bToken(ctx, s.DB, cfg.ID)
	if err != nil {
		return 0, nil, err
	}
	payload := map[string]any{"shortcode": cfg.Menu}
	problem := ""
	if !(s.Cfg.Debug && strings.HasPrefix(o.slug, "demo-")) { // demo ISPs pay from the test phone: nothing to register
		confirm, validate := s.c2bURLs(token)
		if err := s.pay().Vault.RegisterC2B(ctx, cfg, s.Cfg.Hold, confirm, validate); err != nil {
			var e *payments.Error
			if !errors.As(err, &e) {
				return 0, nil, err
			}
			if cfg.Env != "sandbox" {
				if _, err := s.DB.Exec(ctx, `UPDATE payments_mpesaconfig SET c2b_error = $2 WHERE id = $1`, cfg.ID, cut(e.Message, 255)); err != nil {
					return 0, nil, err
				}
				return 0, nil, Fail(400, "c2b_register_failed", "Safaricom didn't accept it: "+e.Message)
			}
			// Safaricom's sandbox registration is often down: on anyway, so the whole path can be tested (the test
			// then sends a pretend payment from Syltech itself)
			problem = cut(sandboxC2BOffline+e.Message, 255)
			payload["safaricom_registered"] = false
		}
	}
	var out *payConfigOut
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE payments_mpesaconfig SET c2b_registered_at = now(), c2b_error = $2 WHERE id = $1`,
			cfg.ID, problem); err != nil {
			return err
		}
		if err := s.auditIn(r, tx, "payments.c2b_enabled", o.isp, "MpesaConfig", cfg.ID, "", payload); err != nil {
			return err
		}
		if err := s.forgetPayWays(ctx, tx, o); err != nil {
			return err
		}
		out, err = s.payConfig(ctx, tx, "mpesa", o.isp)
		return err
	})
	return 200, out, err
}

func (s *Server) testC2B(r *Request) (int, any, error) {
	o, err := s.payOwnerOf(r, true)
	if err != nil {
		return 0, nil, err
	}
	if err := r.limit("c2b-test", r.User.ID, 6, 10*time.Minute); err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	cfg, err := payments.LoadConfig(ctx, s.DB, "mpesa", o.isp)
	if err != nil {
		return 0, nil, err
	}
	var token, problem *string
	if cfg != nil {
		if err := s.DB.QueryRow(ctx, `SELECT CASE WHEN c2b_registered_at IS NOT NULL THEN c2b_token END, c2b_error
			FROM payments_mpesaconfig WHERE id = $1`, cfg.ID).Scan(&token, &problem); err != nil {
			return 0, nil, err
		}
	}
	if token == nil {
		return 0, nil, Fail(400, "c2b_not_registered", "Turn on till/paybill payments first (it registers your addresses with Safaricom).")
	}
	started := Time(time.Now())
	where := "Paybill → business number " + cfg.Menu + ", account number " + payments.TestAccount
	if cfg.Kind == "till" {
		where = "Buy Goods → till " + cfg.Menu
	}
	if cfg.Env == "sandbox" {
		// Safaricom's simulator first; when it (or its registration) is down, Syltech sends the pretend payment
		// through the same path itself, so matching and recording are still tested
		err := error(nil)
		if deref(problem) != "" {
			err = &payments.Error{Message: "Safaricom's sandbox couldn't register this number."}
		} else {
			err = s.pay().Vault.SimulateC2B(ctx, cfg, s.Cfg.Hold, payments.TestAccount)
		}
		note := ""
		if err != nil {
			var e *payments.Error
			if !errors.As(err, &e) {
				return 0, nil, err
			}
			if err := s.pay().PretendC2B(ctx, *token, cfg.Kind, cfg.Menu); err != nil {
				return 0, nil, err
			}
			note = "Safaricom's sandbox is unavailable (" + e.Message + "), so Syltech sent the pretend payment."
		}
		return 200, map[string]any{"started_at": started, "simulated": true, "instructions": note, "received": nil}, nil
	}
	return 200, map[string]any{"started_at": started, "simulated": false, "received": nil,
		"instructions": "From your phone: Lipa na M-Pesa → " + where + " → amount 1. It shows here within seconds."}, nil
}

// parseSince reads a time as pydantic does for the common forms (an offset or Z; none means UTC).
func parseSince(v string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999", "2006-01-02"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func (s *Server) c2bTestResult(r *Request) (int, any, error) {
	raw := r.URL.Query().Get("since")
	if raw == "" {
		return 0, nil, invalid("since", "Field required")
	}
	since, ok := parseSince(raw)
	if !ok {
		return 0, nil, invalid("since", "Input should be a valid datetime")
	}
	o, err := s.payOwnerOf(r, true)
	if err != nil {
		return 0, nil, err
	}
	var amount, payer string
	var receipt *string
	var at time.Time
	var test bool
	err = s.DB.QueryRow(r.Context(), `SELECT amount::text, receipt, created_at, COALESCE(meta->>'payer', ''), COALESCE(meta->>'test' = 'true', false)
		FROM payments_mpesatransaction WHERE `+ownerIs+` AND purpose = 'c2b' AND created_at >= $2 ORDER BY created_at DESC LIMIT 1`,
		o.isp, since).Scan(&amount, &receipt, &at, &payer, &test)
	var got any
	if err == nil {
		got = map[string]any{"amount": amount, "receipt": receipt, "at": pyISO(at), "payer": payer, "test": test}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, err
	}
	return 200, map[string]any{"started_at": Time(since), "simulated": false, "instructions": "", "received": got}, nil
}

// safaricomURLs: this ISP's own callback addresses, to paste into the Daraja portal or send to Safaricom.
func (s *Server) safaricomURLs(r *Request) (int, any, error) {
	o, err := s.payOwnerOf(r, false)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	cfg, err := payments.LoadConfig(ctx, s.DB, "mpesa", o.isp)
	if err != nil {
		return 0, nil, err
	}
	if cfg == nil {
		return 0, nil, notFound("Save your M-Pesa (Daraja) details first; your addresses are made for that paybill or till.")
	}
	token, err := c2bToken(ctx, s.DB, cfg.ID)
	if err != nil {
		return 0, nil, err
	}
	var reg *time.Time
	var problem string
	if err := s.DB.QueryRow(ctx, `SELECT c2b_registered_at, c2b_error FROM payments_mpesaconfig WHERE id = $1`, cfg.ID).
		Scan(&reg, &problem); err != nil {
		return 0, nil, err
	}
	confirm, validate := s.c2bURLs(token)
	short := cfg.Menu
	if short == "" {
		short = cfg.Shortcode
	}
	return 200, map[string]any{"shortcode": short, "kind": cfg.Kind, "confirmation_url": confirm, "validation_url": validate,
		"c2b_registered_at": timePtr(reg), "c2b_error": problem,
		"stk_callback_note": "Nothing to register: Syltech sends a fresh, private callback address with every payment prompt."}, nil
}

// assignPaybillToCustomer: a paybill payment whose account number matched nobody; the ISP says whose it is.
func (s *Server) assignPaybillToCustomer(r *Request) (int, any, error) {
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.tx_id", "Input should be a valid UUID")
	}
	f, err := r.form(4 << 10)
	if err != nil {
		return 0, nil, err
	}
	sub := ""
	if v, ok := f.raw["subscriber_id"]; !ok {
		f.errors["subscriber_id"] = "Field required"
	} else if json.Unmarshal(v, &sub) != nil || !isUUID(sub) {
		f.errors["subscriber_id"] = "Input should be a valid UUID"
	}
	if err := f.done(); err != nil {
		return 0, nil, err
	}
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	var found bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM payments_mpesatransaction WHERE id = $1 AND isp_id = $3
			AND purpose = 'c2b' AND status = 'paid') AND EXISTS (SELECT 1 FROM subscribers_subscriber WHERE id = $2 AND isp_id = $3)`,
		id, sub, t.ISP.ID).Scan(&found); err != nil {
		return 0, nil, err
	}
	if !found {
		return 0, nil, notFound("Payment or customer not found.")
	}
	if err := s.pay().Assign(ctx, t.ISP.ID, id, sub, &r.User.ID, s.auditor(r)); err != nil {
		return 0, nil, paymentError(err)
	}
	out, err := scanPayTx(s.DB.QueryRow(ctx, `SELECT `+payTxCols+` FROM payments_mpesatransaction t WHERE t.id = $1`, id))
	return 200, out, err
}
