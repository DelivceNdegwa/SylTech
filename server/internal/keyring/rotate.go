package keyring

// Key rotation (apps/security/services.py): each owner (an ISP, or Syltech itself) gets a new data key on a
// schedule or on demand, and every secret it owns is re-encrypted under it in one transaction. The old key stays
// readable for a day (work in flight), then is destroyed; anything still on it is moved first, so destroying a
// key can never make a secret unreadable.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"syltech/internal/fernet"
)

const grace = 24 * time.Hour

var nairobi = time.FixedZone("EAT", 3*3600)

// secretTable is a table holding encrypted secrets. A fixed list in the code: these names are the only ones that
// ever reach SQL text, and values always go as $n parameters.
type secretTable struct {
	table   string
	columns []string
	json    bool   // one JSON object of secrets per row (SMS credentials) instead of one token per column
	idType  string // the primary key's type, for unnest
}

var secretTables = []secretTable{
	{"subscribers_subscriber", []string{"password_enc"}, false, "uuid"},
	{"payments_mpesaconfig", []string{"consumer_key_enc", "consumer_secret_enc", "passkey_enc"}, false, "bigint"},
	{"payments_kopokopoconfig", []string{"client_id_enc", "client_secret_enc", "api_key_enc"}, false, "bigint"},
	{"sms_ispsms", []string{"secrets"}, true, "bigint"},
}

func newDataKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.URLEncoding.EncodeToString(b), nil
}

// key is a data key ready to encrypt with.
type key struct {
	id int64
	f  fernet.Keys
}

func (k key) encrypt(plain string) (string, error) {
	tok, err := k.f.Encrypt(plain)
	if err != nil {
		return "", err
	}
	return "k1:" + strconv.FormatInt(k.id, 10) + ":" + tok, nil
}

// makeKey stores a new active data key for an owner, wrapped by the master key.
func (r *Ring) makeKey(ctx context.Context, tx pgx.Tx, isp *string) (key, error) {
	raw, err := newDataKey()
	if err != nil {
		return key{}, err
	}
	wrapped, err := r.Master.Encrypt(raw)
	if err != nil {
		return key{}, err
	}
	f, err := fernet.Parse(raw)
	if err != nil {
		return key{}, err
	}
	k := key{f: f}
	err = tx.QueryRow(ctx, `INSERT INTO security_datakey (isp_id, status, wrapped, created_at) VALUES ($1, 'active', $2, now()) RETURNING id`,
		isp, wrapped).Scan(&k.id)
	return k, err
}

// ownerWhere: a condition on an owner column. Two fixed forms, so each keeps an index-friendly plan.
func ownerWhere(isp *string, n int) string {
	if isp == nil {
		return "isp_id IS NULL"
	}
	return "isp_id = $" + strconv.Itoa(n) + "::uuid"
}

func ownerArgs(isp *string) []any {
	if isp == nil {
		return nil
	}
	return []any{*isp}
}

// reencrypt moves every secret matching `where` in one table onto key k, in batched updates.
func (r *Ring) reencrypt(ctx context.Context, tx pgx.Tx, t secretTable, k key, where string, args []any, onlyOn func(string) bool) (int, error) {
	cols := strings.Join(t.columns, ", ")
	if !t.json { // only rows that hold a secret
		where = "(" + where + ") AND (" + strings.Join(t.columns, " <> '' OR ") + " <> '')"
	}
	rows, err := tx.Query(ctx, `SELECT id::text, `+cols+` FROM `+t.table+` WHERE `+where+` FOR UPDATE`, args...)
	if err != nil {
		return 0, err
	}
	type change struct {
		id   string
		vals []string
	}
	var changes []change
	for rows.Next() {
		vals := make([]string, len(t.columns))
		dest := []any{new(string)}
		for i := range vals {
			if t.json {
				dest = append(dest, new([]byte))
			} else {
				dest = append(dest, &vals[i])
			}
		}
		if err := rows.Scan(dest...); err != nil {
			rows.Close()
			return 0, err
		}
		if t.json {
			vals[0] = string(*dest[1].(*[]byte))
		}
		changes = append(changes, change{id: *dest[0].(*string), vals: vals})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	moved := 0
	ids := make([]string, 0, len(changes))
	out := make([][]string, len(t.columns))
	for _, c := range changes {
		changed := false
		for i, v := range c.vals {
			if t.json {
				m := map[string]string{}
				if err := json.Unmarshal([]byte(v), &m); err != nil {
					return 0, fmt.Errorf("%s %s: %w", t.table, c.id, err)
				}
				for name, tok := range m {
					if tok == "" || (onlyOn != nil && !onlyOn(tok)) {
						continue
					}
					plain, err := r.Decrypt(ctx, tok)
					if err != nil {
						return 0, fmt.Errorf("%s %s: %w", t.table, c.id, err)
					}
					if m[name], err = k.encrypt(plain); err != nil {
						return 0, err
					}
					changed = true
					moved++
				}
				b, _ := json.Marshal(m)
				c.vals[i] = string(b)
				continue
			}
			if v == "" || (onlyOn != nil && !onlyOn(v)) {
				continue
			}
			plain, err := r.Decrypt(ctx, v)
			if err != nil {
				return 0, fmt.Errorf("%s %s: %w", t.table, c.id, err)
			}
			if c.vals[i], err = k.encrypt(plain); err != nil {
				return 0, err
			}
			changed = true
			moved++
		}
		if !changed {
			continue
		}
		ids = append(ids, c.id)
		for i, v := range c.vals {
			out[i] = append(out[i], v)
		}
	}
	for start := 0; start < len(ids); start += 1000 { // one statement per thousand rows
		end := min(start+1000, len(ids))
		set, from, params := []string{}, []string{"$1::text[]"}, []any{ids[start:end]}
		for i, col := range t.columns {
			params = append(params, out[i][start:end])
			n := strconv.Itoa(i + 2)
			from = append(from, "$"+n+"::text[]")
			if t.json {
				set = append(set, col+" = v.c"+strconv.Itoa(i)+"::jsonb")
			} else {
				set = append(set, col+" = v.c"+strconv.Itoa(i))
			}
		}
		names := []string{"id"}
		for i := range t.columns {
			names = append(names, "c"+strconv.Itoa(i))
		}
		if _, err := tx.Exec(ctx, `UPDATE `+t.table+` t SET `+strings.Join(set, ", ")+` FROM unnest(`+strings.Join(from, ", ")+`) AS v(`+
			strings.Join(names, ", ")+`) WHERE t.id = v.id::`+t.idType, params...); err != nil {
			return 0, err
		}
	}
	return moved, nil
}

// Rotation is one owner's rotation, as recorded.
type Rotation struct {
	ID          int64
	Reencrypted int
}

// RotateOwner gives one owner (nil = Syltech) a new data key and re-encrypts all its secrets under it, atomically:
// if anything fails, nothing changes. Older secrets encrypted straight with the master key move onto it too.
func (r *Ring) RotateOwner(ctx context.Context, isp *string, trigger string, actor *string) (Rotation, error) {
	var out Rotation
	err := pgx.BeginFunc(ctx, r.DB, func(tx pgx.Tx) error {
		var old *int64
		err := tx.QueryRow(ctx, `UPDATE security_datakey SET status = 'retired', retired_at = now()
			WHERE status = 'active' AND `+ownerWhere(isp, 1)+` RETURNING id`, ownerArgs(isp)...).Scan(&old)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		k, err := r.makeKey(ctx, tx, isp)
		if err != nil {
			return err
		}
		for _, t := range secretTables {
			n, err := r.reencrypt(ctx, tx, t, k, ownerWhere(isp, 1), ownerArgs(isp), nil)
			if err != nil {
				return err
			}
			out.Reencrypted += n
		}
		label := "Syltech"
		if isp != nil {
			if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT name FROM tenancy_isp WHERE id = $1), $1::text)`, *isp).Scan(&label); err != nil {
				return err
			}
		}
		if err := tx.QueryRow(ctx, `INSERT INTO security_keyrotation (isp_id, owner_label, old_key_id, new_key_id, reencrypted, trigger, actor_id, error, at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, '', now()) RETURNING id`, isp, label, old, k.id, out.Reencrypted, trigger, actor).Scan(&out.ID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_auditlog (action, actor_id, target_type, target_id, target_label, payload, created_at)
			VALUES ('security.key_rotated', $1, 'KeyRotation', $2, '', $3, now())`, actor, strconv.FormatInt(out.ID, 10),
			map[string]any{"owner": label, "trigger": trigger, "reencrypted": out.Reencrypted})
		return err
	})
	return out, err
}

// RotateAll rotates every owner that has a key. One owner's problem doesn't stop the others; it's recorded.
func (r *Ring) RotateAll(ctx context.Context, trigger string, actor *string) (done, failed int, err error) {
	rows, err := r.DB.Query(ctx, `SELECT isp_id::text FROM security_datakey WHERE status = 'active'`)
	if err != nil {
		return 0, 0, err
	}
	owners, err := pgx.CollectRows(rows, pgx.RowTo[*string])
	if err != nil {
		return 0, 0, err
	}
	return r.rotateOwners(ctx, owners, trigger, actor)
}

func (r *Ring) rotateOwners(ctx context.Context, owners []*string, trigger string, actor *string) (done, failed int, err error) {
	for _, isp := range owners {
		if _, err := r.RotateOwner(ctx, isp, trigger, actor); err != nil {
			failed++
			slog.Error("key rotation failed", "isp", isp, "err", err)
			label := "Syltech"
			if isp != nil {
				label = *isp
			}
			if _, e := r.DB.Exec(ctx, `INSERT INTO security_keyrotation (isp_id, owner_label, reencrypted, trigger, actor_id, error, at)
				VALUES ($1, COALESCE((SELECT name FROM tenancy_isp WHERE id = $1), $2), 0, $3, $4, $5, now())`,
				isp, label, trigger, actor, truncate(err.Error(), 255)); e != nil {
				return done, failed, e
			}
			continue
		}
		done++
	}
	return done, failed, nil
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// DestroyRetired crypto-shreds keys retired over a day ago. Anything still on one (a setting saved while its
// owner's rotation ran) is first moved onto the owner's active key; if that fails the key is left readable.
func (r *Ring) DestroyRetired(ctx context.Context) error {
	rows, err := r.DB.Query(ctx, `SELECT id, isp_id::text FROM security_datakey WHERE status = 'retired' AND retired_at < $1`, time.Now().Add(-grace))
	if err != nil {
		return err
	}
	type retired struct {
		id  int64
		isp *string
	}
	var keys []retired
	for rows.Next() {
		var k retired
		if err := rows.Scan(&k.id, &k.isp); err != nil {
			rows.Close()
			return err
		}
		keys = append(keys, k)
	}
	rows.Close()
	for _, old := range keys {
		marker := "k1:" + strconv.FormatInt(old.id, 10) + ":"
		err := pgx.BeginFunc(ctx, r.DB, func(tx pgx.Tx) error {
			active, err := r.activeKey(ctx, tx, old.isp)
			if err != nil {
				return err
			}
			moved := 0
			for _, t := range secretTables {
				// only rows holding a secret on this key: LIKE on the column (text for the JSON one); the marker
				// is a parameter, so nothing in it is read as SQL
				var conds []string
				for _, col := range t.columns {
					if t.json {
						conds = append(conds, col+"::text LIKE '%' || $1 || '%'")
					} else {
						conds = append(conds, col+" LIKE $1 || '%'")
					}
				}
				n, err := r.reencrypt(ctx, tx, t, active, "("+strings.Join(conds, " OR ")+")", []any{marker},
					func(tok string) bool { return strings.HasPrefix(tok, marker) })
				if err != nil {
					return err
				}
				moved += n
			}
			if moved > 0 {
				slog.Warn("moved secrets off a retired key before destroying it", "key", old.id, "moved", moved)
			}
			_, err = tx.Exec(ctx, `UPDATE security_datakey SET status = 'destroyed', wrapped = '', destroyed_at = now()
				WHERE id = $1 AND status = 'retired'`, old.id)
			return err
		})
		if err != nil {
			slog.Error("couldn't move secrets off a retired key; not destroying it", "key", old.id, "err", err)
			continue
		}
		r.forget(old.id)
	}
	return nil
}

// activeKey is an owner's active key, made if it has none.
func (r *Ring) activeKey(ctx context.Context, tx pgx.Tx, isp *string) (key, error) {
	var id int64
	err := tx.QueryRow(ctx, `SELECT id FROM security_datakey WHERE status = 'active' AND `+ownerWhere(isp, 1), ownerArgs(isp)...).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return r.makeKey(ctx, tx, isp)
	}
	if err != nil {
		return key{}, err
	}
	f, err := r.dataKey(ctx, id)
	return key{id: id, f: f}, err
}

func (r *Ring) forget(id int64) {
	r.mu.Lock()
	delete(r.cache, id)
	r.mu.Unlock()
}

// NextRotation: the next run at the configured local time, one period after the last run (or the first
// upcoming slot). Zero for "off".
func NextRotation(period string, at time.Duration, last *time.Time, now time.Time) time.Time {
	slot := func(d time.Time) time.Time {
		return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, nairobi).Add(at)
	}
	if last != nil {
		l := last.In(nairobi)
		switch period {
		case "daily":
			return slot(l.AddDate(0, 0, 1))
		case "weekly":
			return slot(l.AddDate(0, 0, 7))
		case "monthly":
			y, m := l.Year(), l.Month()+1
			days := time.Date(y, m+1, 0, 0, 0, 0, 0, nairobi).Day()
			return slot(time.Date(y, m, min(l.Day(), days), 0, 0, 0, 0, nairobi))
		}
		return time.Time{}
	}
	if period != "daily" && period != "weekly" && period != "monthly" {
		return time.Time{}
	}
	local := now.In(nairobi)
	if s := slot(local); s.After(local) {
		return s
	}
	return slot(local.AddDate(0, 0, 1))
}

// Scheduled runs every few minutes: when the slot has come, it claims it (so it runs once), rotates everyone;
// and it destroys retired keys past their grace period.
func (r *Ring) Scheduled(ctx context.Context) error {
	due := false
	err := pgx.BeginFunc(ctx, r.DB, func(tx pgx.Tx) error {
		var period string
		var atText string
		var last, next *time.Time
		err := tx.QueryRow(ctx, `SELECT rotation_period, rotation_time::text, last_rotation_at, next_rotation_at FROM security_securitysettings
			WHERE id = 1 FOR UPDATE`).Scan(&period, &atText, &last, &next)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // made when an admin first opens Security settings
		}
		if err != nil {
			return err
		}
		at, err := timeOfDay(atText)
		if err != nil {
			return err
		}
		now := time.Now()
		switch {
		case period == "off":
			return nil
		case next == nil:
			n := NextRotation(period, at, last, now)
			_, err := tx.Exec(ctx, `UPDATE security_securitysettings SET next_rotation_at = $1 WHERE id = 1`, n)
			return err
		case now.Before(*next):
			return nil
		}
		due = true
		_, err = tx.Exec(ctx, `UPDATE security_securitysettings SET last_rotation_at = $1, next_rotation_at = $2 WHERE id = 1`,
			now, NextRotation(period, at, &now, now))
		return err
	})
	if err != nil {
		return err
	}
	var errs []error
	if due {
		done, failed, err := r.RotateAll(ctx, "scheduled", nil)
		slog.Info("scheduled key rotation", "rotated", done, "failed", failed)
		errs = append(errs, err)
	}
	errs = append(errs, r.DestroyRetired(ctx))
	return errors.Join(errs...)
}

// timeOfDay reads Postgres' "03:00:00".
func timeOfDay(s string) (time.Duration, error) {
	t, err := time.Parse("15:04:05", s[:min(len(s), 8)])
	if err != nil {
		return 0, fmt.Errorf("rotation time %q: %w", s, err)
	}
	return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute + time.Duration(t.Second())*time.Second, nil
}

// Encrypt stores a secret for an owner (nil = Syltech) under its active key, made if it has none.
func (r *Ring) Encrypt(ctx context.Context, isp *string, plain string) (string, error) {
	var out string
	err := pgx.BeginFunc(ctx, r.DB, func(tx pgx.Tx) error {
		k, err := r.activeKey(ctx, tx, isp)
		if err != nil {
			return err
		}
		out, err = k.encrypt(plain)
		return err
	})
	return out, err
}
