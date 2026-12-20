package api

// Platform → Security (apps/security/api.py): the data-key rotation schedule and history, "rotate now", the
// customer SMS sign-in switch, and the danger zone (each gateway's dev/prod payment mode). Rotation itself is
// internal/keyring; a "rotate now" runs as a goroutine with its own deadline, not a queued job.

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"syltech/internal/keyring"
)

var (
	rotationPeriods = []string{"off", "daily", "weekly", "monthly"}
	paymentModes    = []string{"dev", "prod"}
	gateways        = []string{"mpesa", "kopokopo"}
)

const keyGrace = 24 // hours a retired key stays readable (keyring's grace period)

func (s *Server) securityRoutes() {
	s.handle("GET /platform/security", platAuth, s.security)
	s.handle("PUT /platform/security", platAuth, s.putSecurity)
	s.handle("GET /platform/security/customer-sign-in", platAuth, s.customerSignIn)
	s.handle("PUT /platform/security/customer-sign-in", platAuth, s.putCustomerSignIn)
	s.handle("POST /platform/security/rotate-now", platAuth, s.rotateAllNow)
	s.handle("POST /platform/security/rotate/{isp}", platAuth, s.rotateISPNow)
	s.handle("GET /platform/security/payment-mode", platAuth, s.paymentMode)
	s.handle("PUT /platform/security/payment-mode", platAuth, s.putPaymentMode)
}

type querier interface {
	execer
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// securityRow makes the single settings row the first time it's needed (Django's settings_row), with the safe
// payment default: real charges everywhere except a development machine; and fills in the next rotation.
func (s *Server) securityRow(ctx context.Context, q querier) error {
	mode := "prod"
	if s.Cfg.Debug {
		mode = "dev"
	}
	if _, err := q.Exec(ctx, `INSERT INTO security_securitysettings (id, rotation_period, rotation_time, customer_sms_sign_in,
		mode_mpesa, mode_kopokopo, test_charge_mpesa, test_charge_kopokopo, updated_at)
		VALUES (1, 'monthly', '03:00', false, $1, $1, 1, 1, now()) ON CONFLICT (id) DO NOTHING`, mode); err != nil {
		return err
	}
	var period, at string
	var last, next *time.Time
	if err := q.QueryRow(ctx, `SELECT rotation_period, rotation_time::text, last_rotation_at, next_rotation_at
		FROM security_securitysettings WHERE id = 1`).Scan(&period, &at, &last, &next); err != nil {
		return err
	}
	if period == "off" || next != nil {
		return nil
	}
	_, err := q.Exec(ctx, `UPDATE security_securitysettings SET next_rotation_at = $1 WHERE id = 1`, nextRotation(period, at, last))
	return err
}

func nextRotation(period, at string, last *time.Time) *time.Time {
	d, err := time.Parse("15:04:05", at[:min(len(at), 8)])
	if err != nil {
		return nil
	}
	n := keyring.NextRotation(period, time.Duration(d.Hour())*time.Hour+time.Duration(d.Minute())*time.Minute, last, time.Now())
	if n.IsZero() {
		return nil
	}
	return &n
}

func (s *Server) securityOut(ctx context.Context) (map[string]any, error) {
	if err := s.securityRow(ctx, s.DB); err != nil {
		return nil, err
	}
	var period, at string
	var last, next *time.Time
	var active, retired, destroyed int
	if err := s.DB.QueryRow(ctx, `SELECT rotation_period, to_char(rotation_time, 'HH24:MI'), last_rotation_at, next_rotation_at,
		(SELECT count(*) FROM security_datakey WHERE status = 'active'), (SELECT count(*) FROM security_datakey WHERE status = 'retired'),
		(SELECT count(*) FROM security_datakey WHERE status = 'destroyed')
		FROM security_securitysettings WHERE id = 1`).Scan(&period, &at, &last, &next, &active, &retired, &destroyed); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT k.owner_label, k.trigger, k.reencrypted, k.error,
		COALESCE(NULLIF(u.full_name, ''), u.email, ''), k.at FROM security_keyrotation k
		LEFT JOIN accounts_user u ON u.id = k.actor_id ORDER BY k.at DESC LIMIT 20`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	recent := []map[string]any{}
	for rows.Next() {
		var owner, trigger, msg, actor string
		var n int
		var when time.Time
		if err := rows.Scan(&owner, &trigger, &n, &msg, &actor, &when); err != nil {
			return nil, err
		}
		recent = append(recent, map[string]any{"owner_label": owner, "trigger": trigger, "reencrypted": n, "error": msg,
			"actor": actor, "at": Time(when)})
	}
	return map[string]any{"rotation_period": period, "rotation_time": at, "last_rotation_at": timePtr(last),
		"next_rotation_at": timePtr(next), "owners_protected": active, "retired_keys_waiting": retired,
		"destroyed_keys": destroyed, "grace_hours": keyGrace, "recent": recent}, rows.Err()
}

func (s *Server) security(r *Request) (int, any, error) {
	out, err := s.securityOut(r.Context())
	return 200, out, err
}

// clockTime reads a time of day the way pydantic does ("03:00", "03:00:15", "03:00:15.5"); seconds are dropped.
func clockTime(v string) (string, bool) {
	for _, layout := range []string{"15:04", "15:04:05", "15:04:05.999999"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t.Format("15:04"), true
		}
	}
	return "", false
}

func (s *Server) putSecurity(r *Request) (int, any, error) {
	var in struct {
		Period *string `json:"rotation_period"`
		Time   *string `json:"rotation_time"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	fields := map[string]string{}
	switch {
	case in.Period == nil:
		fields["rotation_period"] = "Field required"
	case !contains(rotationPeriods, *in.Period):
		fields["rotation_period"] = "Input should be " + quoteList(rotationPeriods)
	}
	var at string
	switch {
	case in.Time == nil:
		fields["rotation_time"] = "Field required"
	default:
		var ok bool
		if at, ok = clockTime(*in.Time); !ok {
			fields["rotation_time"] = "Input should be in a valid time format"
		}
	}
	if len(fields) > 0 {
		return 0, nil, fieldErrors(fields, "rotation_period", "rotation_time")
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := s.securityRow(ctx, tx); err != nil {
			return err
		}
		var last *time.Time
		if err := tx.QueryRow(ctx, `SELECT last_rotation_at FROM security_securitysettings WHERE id = 1 FOR UPDATE`).Scan(&last); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE security_securitysettings SET rotation_period = $1, rotation_time = $2::time,
			next_rotation_at = $3, updated_by_id = $4, updated_at = now() WHERE id = 1`,
			*in.Period, at, nextRotation(*in.Period, at+":00", last), r.User.ID); err != nil {
			return err
		}
		return s.auditIn(r, tx, "security.rotation_schedule_changed", nil, "", "", "", map[string]any{"period": *in.Period, "time": at})
	})
	if err != nil {
		return 0, nil, err
	}
	return s.security(r)
}

// fieldErrors is one 422 naming every bad field; the message is the first in the given order.
func fieldErrors(fields map[string]string, order ...string) *Error {
	first := ""
	for _, k := range order {
		if m, ok := fields[k]; ok {
			first = m
			break
		}
	}
	return Fail(422, "validation_error", first).With(map[string]any{"fields": fields})
}

func (s *Server) customerSignIn(r *Request) (int, any, error) {
	var on bool
	err := s.DB.QueryRow(r.Context(), `SELECT customer_sms_sign_in FROM security_securitysettings WHERE id = 1`).Scan(&on)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, err
	}
	return 200, map[string]bool{"sms": on}, nil
}

func (s *Server) putCustomerSignIn(r *Request) (int, any, error) {
	var in struct {
		SMS *bool `json:"sms"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if in.SMS == nil {
		return 0, nil, invalid("sms", "Field required")
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := s.securityRow(ctx, tx); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE security_securitysettings SET customer_sms_sign_in = $1, updated_by_id = $2, updated_at = now()
			WHERE id = 1 AND customer_sms_sign_in <> $1`, *in.SMS, r.User.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return s.auditIn(r, tx, "security.customer_sms_sign_in_changed", nil, "", "", "", map[string]any{"on": *in.SMS})
	})
	return 200, map[string]bool{"sms": *in.SMS}, err
}

// rotateLater re-encrypts in the background: the admin sees "queued" at once, the history shows the result.
func (s *Server) rotateLater(isp *string, all bool, actor string) {
	if s.Ring == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if all {
			done, failed, err := s.Ring.RotateAll(ctx, "manual", &actor)
			slog.Info("key rotation", "rotated", done, "failed", failed, "err", err)
			return
		}
		if _, err := s.Ring.RotateOwner(ctx, isp, "manual", &actor); err != nil {
			slog.Error("key rotation", "isp", *isp, "err", err)
		}
	}()
}

func (s *Server) rotateAllNow(r *Request) (int, any, error) {
	if err := r.limit("rotate-all", r.User.ID, 3, 10*time.Minute); err != nil {
		return 0, nil, err
	}
	s.rotateLater(nil, true, r.User.ID)
	return 202, map[string]bool{"queued": true}, nil
}

func (s *Server) rotateISPNow(r *Request) (int, any, error) {
	isp := r.PathValue("isp")
	if !isUUID(isp) {
		return 0, nil, invalid("path.isp_id", "Input should be a valid UUID")
	}
	var found bool
	if err := s.DB.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM tenancy_isp WHERE id = $1)`, isp).Scan(&found); err != nil {
		return 0, nil, err
	}
	if !found {
		return 0, nil, notFound("ISP not found.")
	}
	if err := r.limit("rotate-isp", r.User.ID, 20, 10*time.Minute); err != nil {
		return 0, nil, err
	}
	s.rotateLater(&isp, false, r.User.ID)
	return 202, map[string]bool{"queued": true}, nil
}

// ---- danger zone: payment mode ------------------------------------------------------------------------------

func (s *Server) paymentModeOut(ctx context.Context) (map[string]any, error) {
	if err := s.securityRow(ctx, s.DB); err != nil {
		return nil, err
	}
	var mm, mk, bm, bk string
	var cm, ck int
	var am, ak *time.Time
	if err := s.DB.QueryRow(ctx, `SELECT mode_mpesa, test_charge_mpesa, mode_mpesa_changed_at,
		COALESCE((SELECT COALESCE(NULLIF(u.full_name, ''), u.email) FROM accounts_user u WHERE u.id = mode_mpesa_changed_by_id), ''),
		mode_kopokopo, test_charge_kopokopo, mode_kopokopo_changed_at,
		COALESCE((SELECT COALESCE(NULLIF(u.full_name, ''), u.email) FROM accounts_user u WHERE u.id = mode_kopokopo_changed_by_id), '')
		FROM security_securitysettings WHERE id = 1`).Scan(&mm, &cm, &am, &bm, &mk, &ck, &ak, &bk); err != nil {
		return nil, err
	}
	out := map[string]any{
		"mpesa":    map[string]any{"mode": mm, "test_charge": cm, "changed_at": timePtr(am), "changed_by": bm},
		"kopokopo": map[string]any{"mode": mk, "test_charge": ck, "changed_at": timePtr(ak), "changed_by": bk},
	}
	return out, nil
}

func (s *Server) paymentMode(r *Request) (int, any, error) {
	out, err := s.paymentModeOut(r.Context())
	return 200, out, err
}

// The SQL for each gateway is chosen from these, never built from the request.
var modeSQL = map[string][2]string{
	"mpesa": {`SELECT mode_mpesa FROM security_securitysettings WHERE id = 1 FOR UPDATE`,
		`UPDATE security_securitysettings SET mode_mpesa = $1, test_charge_mpesa = $2, updated_at = now(),
			mode_mpesa_changed_at = CASE WHEN $3 THEN now() ELSE mode_mpesa_changed_at END,
			mode_mpesa_changed_by_id = CASE WHEN $3 THEN $4::uuid ELSE mode_mpesa_changed_by_id END WHERE id = 1`},
	"kopokopo": {`SELECT mode_kopokopo FROM security_securitysettings WHERE id = 1 FOR UPDATE`,
		`UPDATE security_securitysettings SET mode_kopokopo = $1, test_charge_kopokopo = $2, updated_at = now(),
			mode_kopokopo_changed_at = CASE WHEN $3 THEN now() ELSE mode_kopokopo_changed_at END,
			mode_kopokopo_changed_by_id = CASE WHEN $3 THEN $4::uuid ELSE mode_kopokopo_changed_by_id END WHERE id = 1`},
}

func (s *Server) putPaymentMode(r *Request) (int, any, error) {
	var in struct {
		Gateway *string `json:"gateway"`
		Mode    *string `json:"mode"`
		Confirm string  `json:"confirm"`
		Charge  *int    `json:"test_charge"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	fields := map[string]string{}
	switch {
	case in.Gateway == nil:
		fields["gateway"] = "Field required"
	case !contains(gateways, *in.Gateway):
		fields["gateway"] = "Input should be " + quoteList(gateways)
	}
	switch {
	case in.Mode == nil:
		fields["mode"] = "Field required"
	case !contains(paymentModes, *in.Mode):
		fields["mode"] = "Input should be " + quoteList(paymentModes)
	}
	charge := 1
	if in.Charge != nil {
		charge = *in.Charge
	}
	switch {
	case charge < 1:
		fields["test_charge"] = "Input should be greater than or equal to 1"
	case charge > 100:
		fields["test_charge"] = "Input should be less than or equal to 100"
	}
	if len(fields) > 0 {
		return 0, nil, fieldErrors(fields, "gateway", "mode", "test_charge")
	}
	ctx := r.Context()
	sql := modeSQL[*in.Gateway]
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := s.securityRow(ctx, tx); err != nil {
			return err
		}
		var old string
		if err := tx.QueryRow(ctx, sql[0]).Scan(&old); err != nil {
			return err
		}
		switching := *in.Mode != old
		if switching && strings.ToLower(strings.TrimSpace(in.Confirm)) != *in.Mode {
			return Fail(400, "confirmation_required", `Type "`+*in.Mode+`" to confirm.`).With(map[string]any{"field": "confirm"})
		}
		if _, err := tx.Exec(ctx, sql[1], *in.Mode, charge, switching, r.User.ID); err != nil {
			return err
		}
		action := "security.test_charge_changed"
		if switching {
			action = "security.payment_mode_changed"
		}
		if err := s.auditIn(r, tx, action, nil, "", "", "", map[string]any{"gateway": *in.Gateway, "from": old, "to": *in.Mode,
			"test_charge": charge}); err != nil {
			return err
		}
		// every payment reads the mode: drop the cached one the moment this commits
		_, err := tx.Exec(ctx, `SELECT pg_notify('syld_forget', 'mode')`)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	Forget("mode")
	return s.paymentMode(r)
}
