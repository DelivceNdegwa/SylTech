package base

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DB is what most writes need: the pool, or an open transaction (so a change and what it causes commit together).
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Audit records an action in the audit log (apps/audit), as the system: no actor, no address.
func Audit(ctx context.Context, db DB, action string, isp any, targetType, targetID, label string, payload any) error {
	if payload == nil {
		payload = map[string]any{}
	}
	if len([]rune(label)) > 120 {
		label = string([]rune(label)[:120])
	}
	_, err := db.Exec(ctx, `INSERT INTO audit_auditlog (action, isp_id, target_type, target_id, target_label, payload, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, now())`, action, isp, targetType, targetID, label, payload)
	return err
}
