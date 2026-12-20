package api

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"syltech/internal/billing"
	"syltech/internal/messages"
	"syltech/internal/payments"
)

// Settings → SMS (the ISP's provider and sender, a test, the wording of automatic messages, the sent log, usage,
// broadcasts) and Platform → SMS (provider templates: made, imported from curl, tested, verified; the fee per unit).
// Sending itself is syld's texter (internal/messages): a message is a row first, sent within seconds.

func (s *Server) smsRoutes() {
	s.handle("GET /isp/sms/providers", ispAuth, s.smsProviders)
	s.handle("GET /isp/sms/config", ispAuth, s.smsConfig)
	s.handle("PUT /isp/sms/config", ispAuth, s.putSMSConfig)
	s.handle("POST /isp/sms/config/test", ispAuth, s.testSMSConfig)
	s.handle("GET /isp/sms/templates", ispAuth, s.smsTemplates)
	s.handle("PUT /isp/sms/templates/action/{action}", ispAuth, s.putActionTemplate)
	s.handle("POST /isp/sms/templates/custom", ispAuth, s.addCustomTemplate)
	s.handle("PUT /isp/sms/templates/custom/{id}", ispAuth, s.editCustomTemplate)
	s.handle("DELETE /isp/sms/templates/custom/{id}", ispAuth, s.deleteCustomTemplate)
	s.handle("GET /isp/sms/messages", ispAuth, s.smsMessages)
	s.handle("GET /isp/sms/usage", ispAuth, s.smsUsage)
	s.handle("POST /isp/sms/broadcasts/preview", ispAuth, s.previewBroadcast)
	s.handle("POST /isp/sms/broadcasts", ispAuth, s.sendBroadcast)
	s.handle("GET /isp/sms/broadcasts", ispAuth, s.listBroadcasts)

	s.handle("GET /platform/sms/providers", platAuth, s.platformSMSProviders)
	s.handle("POST /platform/sms/providers", platAuth, s.createSMSProvider)
	s.handle("GET /platform/sms/providers/{id}", platAuth, s.getSMSProvider)
	s.handle("PUT /platform/sms/providers/{id}", platAuth, s.updateSMSProvider)
	s.handle("DELETE /platform/sms/providers/{id}", platAuth, s.deleteSMSProvider)
	s.handle("POST /platform/sms/parse-curl", platAuth, s.parseCurl)
	s.handle("POST /platform/sms/providers/{id}/test", platAuth, s.testSMSProvider)
	s.handle("POST /platform/sms/providers/{id}/status", platAuth, s.smsProviderStatus)
	s.handle("GET /platform/sms/pricing", platAuth, s.smsPricing)
	s.handle("PUT /platform/sms/pricing", platAuth, s.putSMSPricing)
}

var (
	smsManage = []string{owner, admin}
	smsSend   = []string{owner, admin, ispSupport}
)

// smsPhone: a Kenyan mobile number as stored (2547XXXXXXXX), or the 400 Django gave.
func smsPhone(v, field string) (string, error) {
	if p := payments.NormalizePhone(v); p != "" {
		return p, nil
	}
	return "", Fail(400, "validation_error", "Enter a Kenyan mobile number, e.g. 0712 345 678.").With(map[string]any{"field": field})
}

func textProblem(msg string) error {
	return Fail(400, "validation_error", msg).With(map[string]any{"field": "body"})
}

// ---- reading pydantic's richer fields ---------------------------------------------------------------------

// strings: a {name: text} object (missing: empty).
func (f *form) strMap(k string) map[string]string {
	out := map[string]string{}
	v, ok := f.raw[k]
	if !ok {
		return out
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(v, &m) != nil || m == nil {
		f.errors[k] = "Input should be a valid dictionary"
		return out
	}
	for name, e := range m {
		var x string
		if json.Unmarshal(e, &x) != nil || isNull(e) {
			f.errors[k+"."+name] = "Input should be a valid string"
			continue
		}
		out[name] = x
	}
	return out
}

func (f *form) object(k string) map[string]any {
	v, ok := f.raw[k]
	if !ok {
		return map[string]any{}
	}
	var m map[string]any
	if json.Unmarshal(v, &m) != nil || m == nil {
		f.errors[k] = "Input should be a valid dictionary"
		return map[string]any{}
	}
	return m
}

func (f *form) strList(k string, most int) []string {
	out := []string{}
	v, ok := f.raw[k]
	if !ok {
		return out
	}
	var items []json.RawMessage
	if json.Unmarshal(v, &items) != nil || items == nil {
		f.errors[k] = "Input should be a valid list"
		return out
	}
	if len(items) > most { // pydantic stops at the length: the items aren't looked at
		f.errors[k] = "List should have at most " + strconv.Itoa(most) + " items after validation, not " + strconv.Itoa(len(items))
		return out
	}
	for i, e := range items {
		var x string
		if json.Unmarshal(e, &x) != nil || isNull(e) {
			f.errors[k+"."+strconv.Itoa(i)] = "Input should be a valid string"
			continue
		}
		out = append(out, x)
	}
	return out
}

func (f *form) objList(k string, most int) []map[string]any {
	out := []map[string]any{}
	v, ok := f.raw[k]
	if !ok {
		return out
	}
	var items []json.RawMessage
	if json.Unmarshal(v, &items) != nil || items == nil {
		f.errors[k] = "Input should be a valid list"
		return out
	}
	if len(items) > most {
		f.errors[k] = "List should have at most " + strconv.Itoa(most) + " items after validation, not " + strconv.Itoa(len(items))
		return out
	}
	for i, e := range items {
		var m map[string]any
		if json.Unmarshal(e, &m) != nil || m == nil {
			f.errors[k+"."+strconv.Itoa(i)] = "Input should be a valid dictionary"
			continue
		}
		out = append(out, m)
	}
	return out
}

// uuidOrNil: a UUID, or nil when absent or null.
func (f *form) uuidOrNil(k string) *string {
	v, ok := f.value(k)
	if !ok {
		return nil
	}
	var x string
	if json.Unmarshal(v, &x) != nil || !isUUID(x) {
		f.errors[k] = "Input should be a valid UUID"
		return nil
	}
	x = strings.ToLower(x)
	return &x
}

// ---- the ISP's settings -------------------------------------------------------------------------------------

func (s *Server) smsProviders(r *Request) (int, any, error) {
	if _, err := s.tenant(r); err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(r.Context(), `SELECT id::text, name, website, secret_fields, sender_label, notes FROM sms_provider
		WHERE status = 'verified' ORDER BY name`)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, site, label, notes string
		var fields json.RawMessage
		if err := rows.Scan(&id, &name, &site, &fields, &label, &notes); err != nil {
			return 0, nil, err
		}
		out = append(out, map[string]any{"id": id, "name": name, "website": site, "secret_fields": fields, "sender_label": label, "notes": notes})
	}
	return 200, out, rows.Err()
}

type smsConfig struct {
	ID              int64
	ProviderID      *string
	ProviderName    string
	ProviderStatus  string
	Fields          []map[string]any
	Label           string
	Secrets         map[string]string
	Sender          string
	Enabled, Alerts bool
	AlertPhone      string
	TestAt          *time.Time
	TestOK          *bool
	TestMessage     string
}

// smsConfigOf: the ISP's settings (defaults when none are saved yet).
func smsConfigOf(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, isp string, lock bool) (*smsConfig, error) {
	c := &smsConfig{Enabled: true, Alerts: true, Label: "Sender ID", Secrets: map[string]string{}}
	var fields, secrets []byte
	var name, status, label *string
	query := `SELECT s.id, s.provider_id::text, p.name, p.status, COALESCE(p.secret_fields, '[]'), p.sender_label, s.secrets, s.sender_id,
			s.enabled, s.system_alerts, s.alert_phone, s.last_test_at, s.last_test_ok, s.last_test_message
		FROM sms_ispsms s LEFT JOIN sms_provider p ON p.id = s.provider_id WHERE s.isp_id = $1`
	if lock {
		query += ` FOR UPDATE OF s`
	}
	err := q.QueryRow(ctx, query, isp).Scan(&c.ID, &c.ProviderID, &name, &status, &fields, &label, &secrets, &c.Sender,
		&c.Enabled, &c.Alerts, &c.AlertPhone, &c.TestAt, &c.TestOK, &c.TestMessage)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if name != nil {
		c.ProviderName, c.ProviderStatus, c.Label = *name, *status, *label
		_ = json.Unmarshal(fields, &c.Fields)
	}
	_ = json.Unmarshal(secrets, &c.Secrets)
	return c, nil
}

func (c *smsConfig) keys() []string {
	var out []string
	for _, f := range c.Fields {
		k, _ := f["key"].(string)
		out = append(out, k)
	}
	return out
}

// ready: saved, switched on, a verified provider, every credential and a sender name.
func (c *smsConfig) ready() bool {
	if c.ID == 0 || !c.Enabled || c.ProviderID == nil || c.ProviderStatus != "verified" || c.Sender == "" {
		return false
	}
	for _, k := range c.keys() {
		if c.Secrets[k] == "" {
			return false
		}
	}
	return true
}

func (s *Server) smsConfigOut(ctx context.Context, isp *ISP) (map[string]any, error) {
	c, err := smsConfigOf(ctx, s.DB, isp.ID, false)
	if err != nil {
		return nil, err
	}
	fields := []map[string]any{}
	for _, f := range c.Fields {
		fields = append(fields, map[string]any{"key": f["key"], "label": f["label"]})
	}
	set := []string{}
	for k, v := range c.Secrets {
		if v != "" {
			set = append(set, k)
		}
	}
	sort.Strings(set)
	return map[string]any{"provider_id": c.ProviderID, "provider_name": c.ProviderName, "secret_fields": fields, "secrets_set": set,
		"sender_label": c.Label, "sender_id": c.Sender, "enabled": c.Enabled, "system_alerts": c.Alerts, "alert_phone": c.AlertPhone,
		"ready": c.ready(), "sms_addon": addonOn(isp, "sms"), "last_test_at": timePtr(c.TestAt), "last_test_ok": c.TestOK,
		"last_test_message": c.TestMessage}, nil
}

func (s *Server) smsConfig(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	out, err := s.smsConfigOut(r.Context(), t.ISP)
	return 200, out, err
}

func (s *Server) putSMSConfig(r *Request) (int, any, error) {
	f, err := r.form(64 << 10)
	if err != nil {
		return 0, nil, err
	}
	provider := f.uuidOrNil("provider_id")
	typed := f.strMap("secrets")
	sender := f.text("sender_id", 0, 40, ptr(""))
	enabled, alerts := f.flag("enabled", ptr(true)), f.flag("system_alerts", ptr(true))
	alertPhone := f.text("alert_phone", 0, 20, ptr(""))
	if err := f.done("provider_id", "secrets", "sender_id", "enabled", "system_alerts", "alert_phone"); err != nil {
		return 0, nil, err
	}
	t, err := s.tenant(r, smsManage...)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	var providerName *string
	if provider != nil {
		var name string
		err := s.DB.QueryRow(ctx, `SELECT name FROM sms_provider WHERE id = $1 AND status = 'verified'`, *provider).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, Fail(400, "validation_error", "Pick one of the providers in the list.").With(map[string]any{"field": "provider_id"})
		}
		if err != nil {
			return 0, nil, err
		}
		providerName = &name
	}
	alert := ""
	if strings.TrimSpace(alertPhone) != "" {
		if alert, err = smsPhone(alertPhone, "alert_phone"); err != nil {
			return 0, nil, err
		}
	}
	secrets := map[string]string{}
	changed := []string{}
	for k, v := range typed {
		if v = strings.TrimSpace(v); v != "" {
			if len([]rune(v)) > 500 {
				return 0, nil, Fail(400, "validation_error", "That credential is too long.")
			}
			secrets[k] = v
			changed = append(changed, k)
		}
	}
	sort.Strings(changed)
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO sms_ispsms (isp_id, secrets, sender_id, enabled, system_alerts, alert_phone, last_test_message, updated_at)
			VALUES ($1, '{}', '', true, true, '', '', now()) ON CONFLICT (isp_id) DO NOTHING`, t.ISP.ID); err != nil {
			return err
		}
		c, err := smsConfigOf(ctx, tx, t.ISP.ID, true)
		if err != nil {
			return err
		}
		stored := c.Secrets
		if provider != nil && (c.ProviderID == nil || *c.ProviderID != *provider) { // another company's keys mean nothing here
			c.ProviderID, stored = provider, map[string]string{}
			var fields []byte
			if err := tx.QueryRow(ctx, `SELECT secret_fields FROM sms_provider WHERE id = $1`, *provider).Scan(&fields); err != nil {
				return err
			}
			c.Fields = nil
			_ = json.Unmarshal(fields, &c.Fields)
		}
		allowed := map[string]bool{}
		for _, k := range c.keys() {
			allowed[k] = true
		}
		for k, v := range secrets {
			if allowed[k] {
				enc, err := s.Ring.Encrypt(ctx, &t.ISP.ID, v) // with the ISP's own key
				if err != nil {
					return err
				}
				stored[k] = enc
			}
		}
		kept := map[string]string{}
		for k, v := range stored {
			if allowed[k] {
				kept[k] = v
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE sms_ispsms SET provider_id = $2, secrets = $3, sender_id = $4, enabled = $5, system_alerts = $6,
				alert_phone = $7, last_test_at = NULL, last_test_ok = NULL, last_test_message = '', updated_at = now()
			WHERE isp_id = $1`, t.ISP.ID, c.ProviderID, kept, strings.TrimSpace(sender), enabled, alerts, alert); err != nil {
			return err
		}
		return s.auditIn(r, tx, "sms.settings_saved", &t.ISP.ID, "", "", "", map[string]any{"provider": providerName, "sender_id": sender,
			"secrets_changed": changed, "enabled": enabled, "system_alerts": alerts})
	})
	if err != nil {
		return 0, nil, err
	}
	out, err := s.smsConfigOut(ctx, t.ISP)
	return 200, out, err
}

// testSMSConfig sends a real test with the saved settings, like any other message (it shows under Sent) but at once.
func (s *Server) testSMSConfig(r *Request) (int, any, error) {
	f, err := r.form(64 << 10)
	if err != nil {
		return 0, nil, err
	}
	to, message := f.text("to", 0, 20, nil), f.text("message", 0, 300, ptr(""))
	if err := f.done("to", "message"); err != nil {
		return 0, nil, err
	}
	t, err := s.tenant(r, smsManage...)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	c, err := smsConfigOf(ctx, s.DB, t.ISP.ID, false)
	if err != nil {
		return 0, nil, err
	}
	if c.ID == 0 || c.ProviderID == nil {
		return 0, nil, Fail(400, "sms_not_ready", "Choose a provider and save your details first.")
	}
	if !c.ready() {
		return 0, nil, Fail(400, "sms_not_ready", "Fill in every field and save before testing.")
	}
	phone, err := smsPhone(to, "to")
	if err != nil {
		return 0, nil, err
	}
	body := strings.TrimSpace(message)
	if body == "" {
		body = "Test from " + t.ISP.Name + " on Syltech. SMS is working."
	}
	id, err := messages.QueueSMS(ctx, s.DB, t.ISP.ID, phone, body, "test", "", "", nil)
	if err != nil {
		return 0, nil, err
	}
	texter := &messages.Texter{DB: s.DB, Ring: s.Ring, Debug: s.Cfg.Debug, Hold: s.Cfg.Hold}
	result, err := texter.SendNow(ctx, id)
	if err != nil {
		return 0, nil, err
	}
	var status, providerID, problem string
	if err := s.DB.QueryRow(ctx, `SELECT status, provider_message_id, error FROM sms_message WHERE id = $1`, id).Scan(&status, &providerID, &problem); err != nil {
		return 0, nil, err
	}
	if result == "retry" {
		if _, err := s.DB.Exec(ctx, `UPDATE sms_message SET status = 'failed', error = 'The provider couldn''t be reached.' WHERE id = $1`, id); err != nil {
			return 0, nil, err
		}
		status, problem = "failed", "The provider couldn't be reached. Check the details and try again."
	}
	ok := status == "sent"
	msg := problem
	switch {
	case ok && providerID != "":
		msg = "Sent. The provider's message ID is " + providerID + "."
	case ok:
		msg = "Sent."
	case msg == "":
		msg = "It didn't go through."
	}
	if _, err := s.DB.Exec(ctx, `UPDATE sms_ispsms SET last_test_at = now(), last_test_ok = $2, last_test_message = $3 WHERE id = $1`,
		c.ID, ok, cut(msg, 255)); err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"ok": ok, "message": msg, "status": nil, "response": "", "request": map[string]any{}}, nil
}

// ---- wording ------------------------------------------------------------------------------------------------

func actionOut(id *int64, a messages.Action, body string, enabled bool) map[string]any {
	return map[string]any{"id": id, "action": a.Key, "name": a.Name, "when": a.When, "body": body, "default_body": a.Body,
		"enabled": enabled, "custom": false}
}

func customOut(id int64, name, body string, enabled bool) map[string]any {
	return map[string]any{"id": id, "action": "", "name": name, "when": "Used for broadcasts.", "body": body, "default_body": "",
		"enabled": enabled, "custom": true}
}

func (s *Server) smsTemplates(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	type row struct {
		id         int64
		name, body string
		enabled    bool
	}
	saved := map[string]row{}
	custom := []map[string]any{}
	// the saved wording of automatic messages, then the ISP's own broadcast texts by name
	for _, q := range []string{`SELECT id, action, name, body, enabled FROM sms_template WHERE isp_id = $1 AND action <> ''`,
		`SELECT id, action, name, body, enabled FROM sms_template WHERE isp_id = $1 AND action = '' ORDER BY name LIMIT 100`} {
		rows, err := s.DB.Query(ctx, q, t.ISP.ID)
		if err != nil {
			return 0, nil, err
		}
		for rows.Next() {
			var x row
			var action string
			if err := rows.Scan(&x.id, &action, &x.name, &x.body, &x.enabled); err != nil {
				rows.Close()
				return 0, nil, err
			}
			if action == "" {
				custom = append(custom, customOut(x.id, x.name, x.body, x.enabled))
			} else {
				saved[action] = x
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, nil, err
		}
	}
	actions := []map[string]any{}
	for _, a := range messages.ActionList {
		if x, ok := saved[a.Key]; ok {
			actions = append(actions, actionOut(&x.id, a, x.body, x.enabled))
		} else {
			actions = append(actions, actionOut(nil, a, a.Body, true))
		}
	}
	return 200, map[string]any{"actions": actions, "custom": custom, "placeholders": messages.PlaceholdersJSON()}, nil
}

func (s *Server) putActionTemplate(r *Request) (int, any, error) {
	f, err := r.form(64 << 10)
	if err != nil {
		return 0, nil, err
	}
	body, enabled := f.text("body", 0, 640, nil), f.flag("enabled", ptr(true))
	if err := f.done("body", "enabled"); err != nil {
		return 0, nil, err
	}
	t, err := s.tenant(r, smsManage...)
	if err != nil {
		return 0, nil, err
	}
	a, ok := messages.ActionByKey(r.PathValue("action"))
	if !ok {
		return 0, nil, notFound("No such message.")
	}
	text, problem := messages.CheckText(body)
	if problem != "" {
		return 0, nil, textProblem(problem)
	}
	var id int64
	err = s.DB.QueryRow(r.Context(), `INSERT INTO sms_template (isp_id, action, name, body, enabled, updated_at) VALUES ($1, $2, $3, $4, $5, now())
		ON CONFLICT (isp_id, action) WHERE action <> '' DO UPDATE SET name = EXCLUDED.name, body = EXCLUDED.body, enabled = EXCLUDED.enabled,
			updated_at = now() RETURNING id`, t.ISP.ID, a.Key, a.Name, text, enabled).Scan(&id)
	if err != nil {
		return 0, nil, err
	}
	return 200, actionOut(&id, a, text, enabled), nil
}

func (r *Request) customForm() (string, string, error) {
	f, err := r.form(64 << 10)
	if err != nil {
		return "", "", err
	}
	name, body := f.text("name", 2, 60, nil), f.text("body", 0, 640, nil)
	return name, body, f.done("name", "body")
}

func (s *Server) addCustomTemplate(r *Request) (int, any, error) {
	name, body, err := r.customForm()
	if err != nil {
		return 0, nil, err
	}
	t, err := s.tenant(r, smsSend...)
	if err != nil {
		return 0, nil, err
	}
	text, problem := messages.CheckText(body)
	if problem != "" {
		return 0, nil, textProblem(problem)
	}
	var id int64
	if err := s.DB.QueryRow(r.Context(), `INSERT INTO sms_template (isp_id, action, name, body, enabled, updated_at)
		VALUES ($1, '', $2, $3, true, now()) RETURNING id`, t.ISP.ID, strings.TrimSpace(name), text).Scan(&id); err != nil {
		return 0, nil, err
	}
	return 201, customOut(id, strings.TrimSpace(name), text, true), nil
}

func (s *Server) editCustomTemplate(r *Request) (int, any, error) {
	id, err := pathID(r, "template_id")
	if err != nil {
		return 0, nil, err
	}
	name, body, err := r.customForm()
	if err != nil {
		return 0, nil, err
	}
	t, err := s.tenant(r, smsSend...)
	if err != nil {
		return 0, nil, err
	}
	var exists bool
	if err := s.DB.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM sms_template WHERE id = $1 AND isp_id = $2 AND action = '')`, id, t.ISP.ID).
		Scan(&exists); err != nil {
		return 0, nil, err
	}
	if !exists {
		return 0, nil, notFound("Message not found.")
	}
	text, problem := messages.CheckText(body)
	if problem != "" {
		return 0, nil, textProblem(problem)
	}
	var enabled bool
	if err := s.DB.QueryRow(r.Context(), `UPDATE sms_template SET name = $3, body = $4, updated_at = now() WHERE id = $1 AND isp_id = $2
		RETURNING enabled`, id, t.ISP.ID, strings.TrimSpace(name), text).Scan(&enabled); err != nil {
		return 0, nil, err
	}
	return 200, customOut(id, strings.TrimSpace(name), text, enabled), nil
}

func (s *Server) deleteCustomTemplate(r *Request) (int, any, error) {
	id, err := pathID(r, "template_id")
	if err != nil {
		return 0, nil, err
	}
	t, err := s.tenant(r, smsSend...)
	if err != nil {
		return 0, nil, err
	}
	_, err = s.DB.Exec(r.Context(), `DELETE FROM sms_template WHERE id = $1 AND isp_id = $2 AND action = ''`, id, t.ISP.ID)
	return 200, map[string]bool{"ok": true}, err
}

// ---- the sent log and this month's use -------------------------------------------------------------------------

var (
	smsPurposes = []string{"action", "broadcast", "system", "test"}
	smsStatuses = []string{"queued", "sent", "failed"}
)

func (s *Server) smsMessages(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	before, err := r.queryInt64("before")
	if err != nil {
		return 0, nil, err
	}
	limit, err := r.queryInt("limit", 30, 1, 100)
	if err != nil {
		return 0, nil, err
	}
	page, err := r.queryInt("page", 0, 1, 10000)
	if err != nil {
		return 0, nil, err
	}
	q := r.URL.Query()
	var purpose, status *string
	if p := q.Get("purpose"); contains(smsPurposes, p) {
		purpose = &p
	}
	if st := q.Get("status"); contains(smsStatuses, st) {
		status = &st
	}
	var after int64 // the cursor: older than this id (0: from the newest)
	if before != nil && *before != 0 && page == 0 {
		after = *before
	}
	offset, take := 0, limit+1
	if page > 0 {
		offset, take = (page-1)*limit, limit
	}
	ctx := r.Context()
	rows, err := s.DB.Query(ctx, `SELECT id, "to", body, units, purpose, action, status, error, created_at, sent_at FROM sms_message
		WHERE isp_id = $1 AND ($2::text IS NULL OR purpose = $2) AND ($3::text IS NULL OR status = $3) AND ($4 = 0 OR id < $4)
		ORDER BY id DESC LIMIT $5 OFFSET $6`, t.ISP.ID, purpose, status, after, take, offset)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	var ids []int64
	for rows.Next() {
		var id int64
		var to, body, purp, action, st, problem string
		var units int
		var at time.Time
		var sent *time.Time
		if err := rows.Scan(&id, &to, &body, &units, &purp, &action, &st, &problem, &at, &sent); err != nil {
			return 0, nil, err
		}
		ids = append(ids, id)
		items = append(items, map[string]any{"id": id, "to": to, "body": body, "units": units, "purpose": purp, "action": action,
			"status": st, "error": problem, "created_at": Time(at), "sent_at": timePtr(sent)})
	}
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	if page > 0 {
		var total int
		if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM sms_message WHERE isp_id = $1 AND ($2::text IS NULL OR purpose = $2)
			AND ($3::text IS NULL OR status = $3)`, t.ISP.ID, purpose, status).Scan(&total); err != nil {
			return 0, nil, err
		}
		return 200, map[string]any{"items": items, "next": nil, "total": total, "page": page}, nil
	}
	var next any
	if len(items) > limit {
		items, next = items[:limit], ids[limit-1]
	}
	return 200, map[string]any{"items": items, "next": next, "total": nil, "page": nil}, nil
}

func (s *Server) smsUsage(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	now := time.Now().In(messages.Nairobi)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, messages.Nairobi)
	var sent, failed int
	var units int64
	var rate string
	if err := s.DB.QueryRow(r.Context(), `SELECT count(*) FILTER (WHERE status = 'sent'), count(*) FILTER (WHERE status = 'failed'),
			COALESCE(sum(units) FILTER (WHERE status = 'sent' AND purpose IN ('action', 'broadcast')), 0),
			COALESCE((SELECT fee_per_unit::text FROM sms_pricing WHERE id = 1), '0')
		FROM sms_message WHERE isp_id = $1 AND created_at >= $2`, t.ISP.ID, month).Scan(&sent, &failed, &units, &rate); err != nil {
		return 0, nil, err
	}
	c, err := billing.Cents(rate)
	if err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"sent": sent, "failed": failed, "billable_units": units, "fee_per_unit": rate,
		"fee": billing.Numeric(c * units), "currency": "KES"}, nil
}

// ---- broadcasts -----------------------------------------------------------------------------------------------

// audienceIn reads who a broadcast is for; saved as Django saved it.
func (f *form) audience() (messages.AudienceFilter, map[string]any) {
	a := messages.AudienceFilter{Kind: "all", State: "active"}
	v, ok := f.raw["audience"]
	if !ok {
		f.errors["audience"] = "Field required"
		return a, nil
	}
	sub := &form{errors: map[string]string{}}
	if json.Unmarshal(v, &sub.raw) != nil || sub.raw == nil {
		sub.raw = map[string]json.RawMessage{} // not an object: the defaults, as Django took it
	}
	a.Kind = sub.choice("kind", "all", []string{"all", "pppoe", "hotspot"})
	a.State = sub.choice("state", "active", []string{"active", "expiring", "expired", "all"})
	router, pkg := sub.uuidOrNil("router_id"), sub.uuidOrNil("package_id")
	for k, e := range sub.errors {
		f.errors["audience."+k] = e
	}
	saved := map[string]any{"kind": a.Kind, "state": a.State, "router_id": router, "package_id": pkg}
	if router != nil {
		a.RouterID = *router
	}
	if pkg != nil {
		a.PackageID = *pkg
	}
	return a, saved
}

func (s *Server) previewBroadcast(r *Request) (int, any, error) {
	f, err := r.form(64 << 10)
	if err != nil {
		return 0, nil, err
	}
	a, _ := f.audience()
	body := f.text("body", 0, 640, ptr(""))
	if err := f.done("audience", "body"); err != nil {
		return 0, nil, err
	}
	t, err := s.tenant(r, smsSend...)
	if err != nil {
		return 0, nil, err
	}
	n, sample, err := messages.Reach(r.Context(), s.DB, t.ISP.ID, a)
	if err != nil {
		return 0, nil, err
	}
	text := ""
	if sample != nil && body != "" {
		sample.ISPName, sample.ISPPhone = t.ISP.Name, t.ISP.Phone
		text = messages.Sample(body, sample)
	}
	units := 0
	if text != "" {
		units = messages.Units(text)
	}
	return 200, map[string]any{"recipients": n, "sample": text, "units": units,
		"excluded_note": "Customers on packages with broadcasts switched off, and customers without a phone number, are left out."}, nil
}

const broadcastCols = `id, body, audience_label, status, total, sent, failed, created_at, finished_at`

func scanBroadcast(row pgx.Row) (map[string]any, error) {
	var id int64
	var body, label, status string
	var total, sent, failed int
	var at time.Time
	var done *time.Time
	if err := row.Scan(&id, &body, &label, &status, &total, &sent, &failed, &at, &done); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "body": body, "audience_label": label, "status": status, "total": total, "sent": sent,
		"failed": failed, "created_at": Time(at), "finished_at": timePtr(done)}, nil
}

func (s *Server) sendBroadcast(r *Request) (int, any, error) {
	f, err := r.form(64 << 10)
	if err != nil {
		return 0, nil, err
	}
	a, saved := f.audience()
	body, label := f.text("body", 0, 640, nil), f.text("label", 0, 160, ptr(""))
	if err := f.done("audience", "body", "label"); err != nil {
		return 0, nil, err
	}
	t, err := s.tenant(r, smsSend...)
	if err != nil {
		return 0, nil, err
	}
	if !addonOn(t.ISP, "sms") {
		return 0, nil, Fail(400, "sms_off", "Switch on SMS in Settings → General first.")
	}
	ctx := r.Context()
	c, err := smsConfigOf(ctx, s.DB, t.ISP.ID, false)
	if err != nil {
		return 0, nil, err
	}
	if !c.ready() {
		return 0, nil, Fail(400, "sms_not_ready", "Set up your SMS provider in Settings → SMS first.")
	}
	text, problem := messages.CheckText(body)
	if problem != "" {
		return 0, nil, textProblem(problem)
	}
	n, _, err := messages.Reach(ctx, s.DB, t.ISP.ID, a)
	if err != nil {
		return 0, nil, err
	}
	if n == 0 {
		return 0, nil, Fail(400, "empty_audience", "No customers match. Widen the filters.")
	}
	if label == "" {
		label = "customers"
	}
	var out map[string]any
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { // the texter starts queued broadcasts within seconds
		var err error
		out, err = scanBroadcast(tx.QueryRow(ctx, `INSERT INTO sms_broadcast (isp_id, body, audience, audience_label, status, total, sent, failed,
				error, created_by_id, created_at) VALUES ($1, $2, $3, $4, 'queued', $5, 0, 0, '', $6, now()) RETURNING `+broadcastCols,
			t.ISP.ID, text, saved, cut(label, 160), n, r.User.ID))
		if err != nil {
			return err
		}
		return s.auditIn(r, tx, "sms.broadcast", &t.ISP.ID, "Broadcast", strconv.FormatInt(out["id"].(int64), 10), "",
			map[string]any{"recipients": n, "audience": saved})
	})
	return 201, out, err
}

func (s *Server) listBroadcasts(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	before, err := r.queryInt64("before")
	if err != nil {
		return 0, nil, err
	}
	limit, err := r.queryInt("limit", 20, 1, 50)
	if err != nil {
		return 0, nil, err
	}
	var after int64
	if before != nil {
		after = *before
	}
	rows, err := s.DB.Query(r.Context(), `SELECT `+broadcastCols+` FROM sms_broadcast WHERE isp_id = $1 AND ($2 = 0 OR id < $2)
		ORDER BY id DESC LIMIT $3`, t.ISP.ID, after, limit+1)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		b, err := scanBroadcast(rows)
		if err != nil {
			return 0, nil, err
		}
		items = append(items, b)
	}
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	var next any
	if len(items) > limit {
		items, next = items[:limit], items[limit-1]["id"]
	}
	return 200, map[string]any{"items": items, "next": next}, nil
}

// ---- Platform: provider templates ------------------------------------------------------------------------------

const providerCols = `p.id::text, p.name, p.website, p.method, p.url, p.body_format, p.headers, p.params, p.secret_fields, p.sender_label,
	p.phone_format, p.success_path, p.success_values, p.message_id_path, p.error_path, p.notes, p.status, p.builtin, p.version,
	(SELECT count(*) FROM sms_ispsms s WHERE s.provider_id = p.id), p.last_test_at, p.last_test_ok, p.last_test_message,
	p.last_test_version, p.verified_at`

func scanProvider(row pgx.Row) (map[string]any, error) {
	var id, name, site, method, address, format, label, phone, successPath, idPath, errPath, notes, status, testMsg string
	var headers, params, fields, values json.RawMessage
	var builtin bool
	var version, inUse int
	var testAt, verified *time.Time
	var testOK *bool
	var testVersion *int
	if err := row.Scan(&id, &name, &site, &method, &address, &format, &headers, &params, &fields, &label, &phone, &successPath, &values,
		&idPath, &errPath, &notes, &status, &builtin, &version, &inUse, &testAt, &testOK, &testMsg, &testVersion, &verified); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "name": name, "website": site, "method": method, "url": address, "body_format": format,
		"headers": headers, "params": params, "secret_fields": fields, "sender_label": label, "phone_format": phone,
		"success_path": successPath, "success_values": values, "message_id_path": idPath, "error_path": errPath, "notes": notes,
		"status": status, "builtin": builtin, "version": version, "in_use": inUse, "last_test_at": timePtr(testAt),
		"last_test_ok": testOK, "last_test_message": testMsg, "last_test_version": testVersion, "verified_at": timePtr(verified)}, nil
}

func (s *Server) provider(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id string) (map[string]any, error) {
	p, err := scanProvider(q.QueryRow(ctx, `SELECT `+providerCols+` FROM sms_provider p WHERE p.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("Provider not found.")
	}
	return p, err
}

func (s *Server) platformSMSProviders(r *Request) (int, any, error) {
	rows, err := s.DB.Query(r.Context(), `SELECT `+providerCols+` FROM sms_provider p ORDER BY p.name`)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		p, err := scanProvider(rows)
		if err != nil {
			return 0, nil, err
		}
		out = append(out, p)
	}
	return 200, out, rows.Err()
}

func (s *Server) getSMSProvider(r *Request) (int, any, error) {
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.provider_id", "Input should be a valid UUID")
	}
	p, err := s.provider(r.Context(), s.DB, id)
	return 200, p, err
}

type providerIn struct {
	name, website, method, url, format, label, phone, successPath, idPath, errPath, notes string
	headers                                                                               map[string]string
	params                                                                                map[string]any
	fields                                                                                []map[string]any
	values                                                                                []string
}

func (r *Request) providerForm() (*providerIn, error) {
	f, err := r.form(256 << 10)
	if err != nil {
		return nil, err
	}
	in := &providerIn{name: f.text("name", 2, 60, nil), website: f.text("website", 0, 200, ptr("")),
		method: f.choice("method", "POST", []string{"GET", "POST"}), url: f.text("url", 0, 300, nil),
		format: f.choice("body_format", "json", []string{"json", "form", "query"}), headers: f.strMap("headers"), params: f.object("params"),
		label: f.text("sender_label", 0, 40, ptr("Sender ID")), phone: f.choice("phone_format", "254", []string{"254", "+254", "0"}),
		successPath: f.text("success_path", 0, 120, ptr("")), idPath: f.text("message_id_path", 0, 120, ptr("")),
		errPath: f.text("error_path", 0, 120, ptr("")), notes: f.text("notes", 0, 2000, ptr(""))}
	in.fields, in.values = f.objList("secret_fields", 8), f.strList("success_values", 10)
	if err := f.done("name", "website", "method", "url", "body_format", "headers", "params", "secret_fields", "sender_label",
		"phone_format", "success_path", "success_values", "message_id_path", "error_path", "notes"); err != nil {
		return nil, err
	}
	// as saved: credentials as {key, label} only, texts trimmed
	for i, fl := range in.fields {
		in.fields[i] = map[string]any{"key": strings.TrimSpace(pyStrOf(fl["key"])), "label": strings.TrimSpace(pyStrOf(fl["label"]))}
	}
	for _, p := range []*string{&in.name, &in.website, &in.method, &in.url, &in.format, &in.label, &in.phone, &in.successPath, &in.idPath,
		&in.errPath, &in.notes} {
		*p = strings.TrimSpace(*p)
	}
	return in, nil
}

// pyStrOf: str(f.get(k, "")) for a credential's key or label.
func pyStrOf(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func (in *providerIn) check() error {
	t := messages.Template{URL: in.url, Method: in.method, BodyFormat: in.format, SuccessPath: in.successPath, Headers: in.headers,
		Params: in.params, SuccessValues: in.values}
	for _, f := range in.fields {
		t.Keys, t.Labels = append(t.Keys, f["key"].(string)), append(t.Labels, f["label"].(string))
	}
	if problem := t.Validate(); problem != "" {
		return Fail(400, "validation_error", problem)
	}
	return nil
}

func nameTakenSMS() error {
	return Fail(400, "validation_error", "There's already a provider with that name.").With(map[string]any{"field": "name"})
}

func (s *Server) createSMSProvider(r *Request) (int, any, error) {
	in, err := r.providerForm()
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	var taken bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sms_provider WHERE upper(name) = upper($1))`, in.name).Scan(&taken); err != nil {
		return 0, nil, err
	}
	if taken {
		return 0, nil, nameTakenSMS()
	}
	if err := in.check(); err != nil {
		return 0, nil, err
	}
	var out map[string]any
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(ctx, `INSERT INTO sms_provider (id, name, website, status, method, url, body_format, headers, params, secret_fields,
				sender_label, phone_format, success_path, success_values, message_id_path, error_path, notes, builtin, version,
				last_test_message, created_at, updated_at)
			VALUES (gen_random_uuid(), $1, $2, 'draft', $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, false, 1, '', now(), now())
			RETURNING id::text`, in.name, in.website, in.method, in.url, in.format, in.headers, in.params, in.fields, in.label, in.phone,
			in.successPath, in.values, in.idPath, in.errPath, in.notes).Scan(&id)
		if isUniqueViolation(err) {
			return nameTakenSMS()
		}
		if err != nil {
			return err
		}
		if out, err = s.provider(ctx, tx, id); err != nil {
			return err
		}
		return s.auditIn(r, tx, "sms.provider_saved", nil, "Provider", id, in.name, map[string]any{"name": in.name, "version": 1, "status": "draft"})
	})
	return 201, out, err
}

// updateSMSProvider: changing how it sends makes a new version; a verified one goes back to draft until tested again.
func (s *Server) updateSMSProvider(r *Request) (int, any, error) {
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.provider_id", "Input should be a valid UUID")
	}
	in, err := r.providerForm()
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	var out map[string]any
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var same bool
		err := tx.QueryRow(ctx, `SELECT method = $2 AND url = $3 AND body_format = $4 AND headers = $5::jsonb AND params = $6::jsonb
				AND secret_fields = $7::jsonb AND phone_format = $8 AND success_path = $9 AND success_values = $10::jsonb
				AND message_id_path = $11 AND error_path = $12
			FROM sms_provider WHERE id = $1 FOR UPDATE`, id, in.method, in.url, in.format, in.headers, in.params, in.fields, in.phone,
			in.successPath, in.values, in.idPath, in.errPath).Scan(&same)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("Provider not found.")
		}
		if err != nil {
			return err
		}
		if err := in.check(); err != nil {
			return err
		}
		var version int
		var status string
		err = tx.QueryRow(ctx, `UPDATE sms_provider SET name = $2, website = $3, method = $4, url = $5, body_format = $6, headers = $7,
				params = $8, secret_fields = $9, sender_label = $10, phone_format = $11, success_path = $12, success_values = $13,
				message_id_path = $14, error_path = $15, notes = $16,
				version = version + CASE WHEN $17 THEN 0 ELSE 1 END,
				status = CASE WHEN NOT $17 AND status = 'verified' THEN 'draft' ELSE status END,
				verified_at = CASE WHEN NOT $17 AND status = 'verified' THEN NULL ELSE verified_at END, updated_at = now()
			WHERE id = $1 RETURNING version, status`, id, in.name, in.website, in.method, in.url, in.format, in.headers, in.params, in.fields,
			in.label, in.phone, in.successPath, in.values, in.idPath, in.errPath, in.notes, same).Scan(&version, &status)
		if isUniqueViolation(err) {
			return nameTakenSMS()
		}
		if err != nil {
			return err
		}
		if out, err = s.provider(ctx, tx, id); err != nil {
			return err
		}
		return s.auditIn(r, tx, "sms.provider_saved", nil, "Provider", id, in.name, map[string]any{"name": in.name, "version": version, "status": status})
	})
	return 200, out, err
}

func (s *Server) deleteSMSProvider(r *Request) (int, any, error) {
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.provider_id", "Input should be a valid UUID")
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var inUse bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sms_ispsms WHERE provider_id = p.id) FROM sms_provider p WHERE p.id = $1 FOR UPDATE`, id).Scan(&inUse)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("Provider not found.")
		}
		if err != nil {
			return err
		}
		if inUse {
			return Fail(400, "provider_in_use", "ISPs use this provider. Switch it off instead.")
		}
		_, err = tx.Exec(ctx, `DELETE FROM sms_provider WHERE id = $1`, id)
		return err
	})
	return 200, map[string]bool{"ok": true}, err
}

func (s *Server) parseCurl(r *Request) (int, any, error) {
	f, err := r.form(64 << 10)
	if err != nil {
		return 0, nil, err
	}
	command := f.text("command", 0, 6000, nil)
	if err := f.done("command"); err != nil {
		return 0, nil, err
	}
	out, problem := messages.ParseCurl(command)
	if problem != "" {
		return 0, nil, Fail(400, "validation_error", problem).With(map[string]any{"field": "command"})
	}
	return 200, out, nil
}

// testSMSProvider acts as an ISP: one real SMS with credentials typed here (never stored). A server that holds
// messages (the test server) shows the request it would send instead.
func (s *Server) testSMSProvider(r *Request) (int, any, error) {
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.provider_id", "Input should be a valid UUID")
	}
	f, err := r.form(64 << 10)
	if err != nil {
		return 0, nil, err
	}
	secrets := f.strMap("secrets")
	sender, to, message := f.text("sender", 0, 40, ptr("")), f.text("to", 0, 20, nil), f.text("message", 0, 300, ptr(""))
	if err := f.done("secrets", "sender", "to", "message"); err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	p, err := messages.LoadProvider(ctx, s.DB, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, notFound("Provider not found.")
	}
	if err != nil {
		return 0, nil, err
	}
	phone, err := smsPhone(to, "to")
	if err != nil {
		return 0, nil, err
	}
	if message = strings.TrimSpace(message); message == "" {
		message = "Syltech provider test. If you got this, it works."
	}
	out := messages.TestSend(ctx, p, s.Cfg.Hold, s.Cfg.Debug, secrets, strings.TrimSpace(sender), phone, message)
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var version int
		if err := tx.QueryRow(ctx, `UPDATE sms_provider SET last_test_at = now(), last_test_ok = $2, last_test_message = $3,
			last_test_version = version WHERE id = $1 RETURNING version`, id, out["ok"], cut(out["message"].(string), 255)).Scan(&version); err != nil {
			return err
		}
		return s.auditIn(r, tx, "sms.provider_tested", nil, "Provider", id, p.Name, map[string]any{"ok": out["ok"], "version": version})
	})
	return 200, out, err
}

func (s *Server) smsProviderStatus(r *Request) (int, any, error) {
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.provider_id", "Input should be a valid UUID")
	}
	f, err := r.form(64 << 10)
	if err != nil {
		return 0, nil, err
	}
	status := ""
	if _, ok := f.raw["status"]; !ok {
		f.errors["status"] = "Field required"
	} else {
		status = f.choice("status", "", []string{"verified", "draft", "disabled"})
	}
	if err := f.done("status"); err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	var out map[string]any
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var name string
		var tested bool
		err := tx.QueryRow(ctx, `SELECT name, COALESCE(last_test_ok AND last_test_version = version, false) FROM sms_provider WHERE id = $1
			FOR UPDATE`, id).Scan(&name, &tested)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("Provider not found.")
		}
		if err != nil {
			return err
		}
		if status == "verified" && !tested {
			return Fail(400, "needs_test", "Send a successful test with this version first.")
		}
		if _, err := tx.Exec(ctx, `UPDATE sms_provider SET status = $2::text, verified_at = CASE WHEN $2::text = 'verified' THEN now() END,
			verified_by_id = CASE WHEN $2::text = 'verified' THEN $3::uuid END, updated_at = now() WHERE id = $1`, id, status, r.User.ID); err != nil {
			return err
		}
		if out, err = s.provider(ctx, tx, id); err != nil {
			return err
		}
		return s.auditIn(r, tx, "sms.provider_"+status, nil, "Provider", id, name, map[string]any{"name": name})
	})
	return 200, out, err
}

// ---- Platform: Syltech's fee per SMS unit ------------------------------------------------------------------------

func (s *Server) smsPricing(r *Request) (int, any, error) {
	var fee string
	err := s.DB.QueryRow(r.Context(), `INSERT INTO sms_pricing (id, fee_per_unit, currency, updated_at) VALUES (1, 0, 'KES', now())
		ON CONFLICT (id) DO UPDATE SET id = 1 RETURNING fee_per_unit::numeric(8, 2)::text`).Scan(&fee)
	return 200, map[string]string{"fee_per_unit": fee}, err
}

func (s *Server) putSMSPricing(r *Request) (int, any, error) {
	f, err := r.form(64 << 10)
	if err != nil {
		return 0, nil, err
	}
	var fee int64
	if v, ok := f.raw["fee_per_unit"]; !ok {
		f.errors["fee_per_unit"] = "Field required"
	} else if c, e := decimalIn("fee_per_unit", v, 8, 2, 100); e != nil {
		f.errors["fee_per_unit"] = e.Details["fields"].(map[string]string)["fee_per_unit"]
	} else if c == nil {
		f.errors["fee_per_unit"] = "Decimal input should be an integer or a valid decimal"
	} else {
		fee = *c
	}
	if err := f.done("fee_per_unit"); err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var before string
		if err := tx.QueryRow(ctx, `INSERT INTO sms_pricing (id, fee_per_unit, currency, updated_at) VALUES (1, 0, 'KES', now())
			ON CONFLICT (id) DO UPDATE SET id = 1 RETURNING fee_per_unit::numeric(8, 2)::text`).Scan(&before); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE sms_pricing SET fee_per_unit = $1::numeric, updated_at = now() WHERE id = 1`, billing.Numeric(fee)); err != nil {
			return err
		}
		return s.auditIn(r, tx, "sms.pricing_updated", nil, "", "", "", map[string]any{"from": before, "to": billing.Numeric(fee)})
	})
	return 200, map[string]string{"fee_per_unit": billing.Numeric(fee)}, err
}
