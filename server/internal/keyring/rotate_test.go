package keyring

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/fernet"
)

func TestNextRotation(t *testing.T) {
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, nairobi) }
	now := at(2026, 11, 14, 10, 0)
	three := 3 * time.Hour
	if !NextRotation("off", three, nil, now).IsZero() {
		t.Error("off")
	}
	if got := NextRotation("daily", three, nil, now); !got.Equal(at(2026, 11, 15, 3, 0)) { // 03:00 passed today
		t.Error(got)
	}
	if got := NextRotation("daily", 23*time.Hour+30*time.Minute, nil, now); !got.Equal(at(2026, 11, 14, 23, 30)) {
		t.Error(got)
	}
	last := at(2026, 11, 14, 3, 0)
	if got := NextRotation("weekly", three, &last, now); !got.Equal(at(2026, 11, 21, 3, 0)) {
		t.Error(got)
	}
	jan31 := at(2026, 1, 31, 3, 0)
	if got := NextRotation("monthly", three, &jan31, now); !got.Equal(at(2026, 2, 28, 3, 0)) {
		t.Error(got)
	}
	dec31 := at(2026, 12, 31, 3, 0)
	if got := NextRotation("monthly", three, &dec31, now); !got.Equal(at(2027, 1, 31, 3, 0)) {
		t.Error(got)
	}
}

type world struct {
	db   *pgxpool.Pool
	ring *Ring
	isp  string
}

func setup(t *testing.T) *world {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := fernet.Parse("cw_0x689RpI-jtRR7oE8h_eQsKImvJapLeSbXpwF4e4=")
	w := &world{db: db, ring: &Ring{DB: db, Master: keys}}
	if err := db.QueryRow(ctx, `INSERT INTO tenancy_isp SELECT (jsonb_populate_record(NULL::tenancy_isp, to_jsonb(i) ||
			jsonb_build_object('id', gen_random_uuid(), 'slug', 'go-key-' || substr(md5(random()::text), 1, 10), 'name', 'Kilimani Fibre'))).*
		FROM (SELECT * FROM tenancy_isp LIMIT 1) i RETURNING id::text`).Scan(&w.isp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM audit_auditlog WHERE action = 'security.key_rotated' AND target_id IN
				(SELECT id::text FROM security_keyrotation WHERE isp_id = $1)`, `DELETE FROM security_keyrotation WHERE isp_id = $1`,
			`DELETE FROM subscribers_subscriber WHERE isp_id = $1`, `DELETE FROM sms_ispsms WHERE isp_id = $1`,
			`DELETE FROM security_datakey WHERE isp_id = $1`, `DELETE FROM tenancy_isp WHERE id = $1`} {
			if _, err := db.Exec(ctx, q, w.isp); err != nil {
				t.Error(q, err)
			}
		}
		db.Close()
	})
	return w
}

func (w *world) subscriber(t *testing.T, token string) string {
	var id string
	if err := w.db.QueryRow(context.Background(), `INSERT INTO subscribers_subscriber SELECT (jsonb_populate_record(NULL::subscribers_subscriber, to_jsonb(s) ||
		jsonb_build_object('id', gen_random_uuid(), 'isp_id', $1::uuid, 'username', 'go-key-' || substr(md5(random()::text), 1, 8),
			'mac_address', '', 'password_enc', $2::text, 'router_id', NULL, 'package_id', NULL))).*
		FROM (SELECT * FROM subscribers_subscriber LIMIT 1) s RETURNING id::text`, w.isp, token).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (w *world) read(t *testing.T, id string) (token, plain string) {
	ctx := context.Background()
	if err := w.db.QueryRow(ctx, `SELECT password_enc FROM subscribers_subscriber WHERE id = $1`, id).Scan(&token); err != nil {
		t.Fatal(err)
	}
	plain, err := w.ring.Decrypt(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	return token, plain
}

func (w *world) smsSecret(t *testing.T) (token, plain string) {
	ctx := context.Background()
	var raw []byte
	if err := w.db.QueryRow(ctx, `SELECT secrets FROM sms_ispsms WHERE isp_id = $1`, w.isp).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	_ = json.Unmarshal(raw, &m)
	plain, err := w.ring.Decrypt(ctx, m["api_key"])
	if err != nil {
		t.Fatal(err)
	}
	return m["api_key"], plain
}

func activeKeyID(t *testing.T, w *world) int64 {
	var id int64
	if err := w.db.QueryRow(context.Background(), `SELECT id FROM security_datakey WHERE isp_id = $1 AND status = 'active'`, w.isp).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func onKey(token string, id int64) bool {
	return strings.HasPrefix(token, "k1:"+strconv.FormatInt(id, 10)+":")
}

func TestRotationReencryptsEverythingAndOldTokensStayReadable(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	isp := w.isp
	pw, err := w.ring.Encrypt(ctx, &isp, "jane-pw")
	if err != nil {
		t.Fatal(err)
	}
	legacy, _ := w.ring.Master.Encrypt("old-pw") // from before per-ISP keys
	sms, _ := w.ring.Encrypt(ctx, &isp, "sms-key")
	secrets, _ := json.Marshal(map[string]string{"api_key": sms})
	if _, err := w.db.Exec(ctx, `INSERT INTO sms_ispsms (isp_id, secrets, sender_id, enabled, system_alerts, alert_phone, last_test_message, updated_at)
		VALUES ($1, $2, 'SYL', true, true, '', '', now())`, isp, secrets); err != nil {
		t.Fatal(err)
	}
	a, b := w.subscriber(t, pw), w.subscriber(t, legacy)
	empty := w.subscriber(t, "")
	old := activeKeyID(t, w)

	rot, err := w.ring.RotateOwner(ctx, &isp, "manual", nil)
	if err != nil {
		t.Fatal(err)
	}
	k := activeKeyID(t, w)
	ta, pa := w.read(t, a)
	tb, pb := w.read(t, b)
	ts, ps := w.smsSecret(t)
	if k == old || !onKey(ta, k) || !onKey(tb, k) || !onKey(ts, k) || pa != "jane-pw" || pb != "old-pw" || ps != "sms-key" || rot.Reencrypted != 3 {
		t.Fatal(k, old, ta[:12], tb[:12], ts[:12], pa, pb, ps, rot)
	}
	if te, _ := w.read(t, empty); te != "" {
		t.Fatal("an empty secret stays empty")
	}
	if p, err := w.ring.Decrypt(ctx, pw); err != nil || p != "jane-pw" { // work in flight still has the old token
		t.Fatal("the old key must stay readable during its grace period", err)
	}
	var status string
	var audits int
	_ = w.db.QueryRow(ctx, `SELECT (SELECT status FROM security_datakey WHERE id = $1),
		(SELECT count(*) FROM audit_auditlog WHERE action = 'security.key_rotated' AND target_id = $2)`, old, strconv.FormatInt(rot.ID, 10)).Scan(&status, &audits)
	if status != "retired" || audits != 1 {
		t.Fatal(status, audits)
	}
}

func TestSecretsLeftOnARetiredKeyAreMovedBeforeItIsDestroyed(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	isp := w.isp
	pw, _ := w.ring.Encrypt(ctx, &isp, "pw")
	a := w.subscriber(t, pw)
	old := activeKeyID(t, w)
	late, _ := w.ring.Encrypt(ctx, &isp, "late-pw") // loaded the old key before the rotation, written after it
	if _, err := w.ring.RotateOwner(ctx, &isp, "manual", nil); err != nil {
		t.Fatal(err)
	}
	b := w.subscriber(t, late)
	lateSMS, _ := json.Marshal(map[string]string{"api_key": late})
	_, _ = w.db.Exec(ctx, `INSERT INTO sms_ispsms (isp_id, secrets, sender_id, enabled, system_alerts, alert_phone, last_test_message, updated_at)
		VALUES ($1, $2, 'SYL', true, true, '', '', now())`, isp, lateSMS)
	if err := w.ring.DestroyRetired(ctx); err != nil { // still in its day of grace: kept
		t.Fatal(err)
	}
	var status string
	_ = w.db.QueryRow(ctx, `SELECT status FROM security_datakey WHERE id = $1`, old).Scan(&status)
	if status != "retired" {
		t.Fatal("destroyed during its grace period")
	}
	_, _ = w.db.Exec(ctx, `UPDATE security_datakey SET retired_at = now() - interval '25 hours' WHERE id = $1`, old)
	if err := w.ring.DestroyRetired(ctx); err != nil {
		t.Fatal(err)
	}
	k := activeKeyID(t, w)
	_ = w.db.QueryRow(ctx, `SELECT status FROM security_datakey WHERE id = $1`, old).Scan(&status)
	ta, pa := w.read(t, a)
	tb, pb := w.read(t, b)
	ts, ps := w.smsSecret(t)
	if status != "destroyed" || !onKey(ta, k) || !onKey(tb, k) || !onKey(ts, k) || pa != "pw" || pb != "late-pw" || ps != "late-pw" {
		t.Fatal(status, pa, pb, ps)
	}
	if _, err := w.ring.Decrypt(ctx, late); err == nil {
		t.Fatal("a destroyed key must not open anything any more")
	}
}

func TestAFailedRotationChangesNothing(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	isp := w.isp
	pw, _ := w.ring.Encrypt(ctx, &isp, "pw")
	a := w.subscriber(t, pw)
	w.subscriber(t, "k1:999999999:not-a-token") // a secret nobody can read any more
	old := activeKeyID(t, w)
	if _, err := w.ring.RotateOwner(ctx, &isp, "manual", nil); err == nil {
		t.Fatal("must fail")
	}
	if ta, pa := w.read(t, a); activeKeyID(t, w) != old || ta != pw || pa != "pw" {
		t.Fatal("a failed rotation changed something")
	}
	done, failed, err := w.ring.rotateOwners(ctx, []*string{&isp}, "manual", nil) // and it's recorded
	var recorded int
	_ = w.db.QueryRow(ctx, `SELECT count(*) FROM security_keyrotation WHERE isp_id = $1 AND error <> ''`, isp).Scan(&recorded)
	if err != nil || done != 0 || failed != 1 || recorded != 1 {
		t.Fatal(done, failed, err, recorded)
	}
}
