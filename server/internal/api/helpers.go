package api

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// isUniqueViolation: the insert or update met a unique constraint (two requests at once).
func isUniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

type pgxTime = time.Time

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

// toAny turns a typed map into the payload shape audit records take.
func toAny[V any](m map[string]V) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// auditTarget records an action by the signed-in person on something (as Django's audit.record with a target):
// staff assisting an ISP are marked "via Syltech".
func (s *Server) auditTarget(r *Request, action string, isp *string, targetType, targetID, label string, payload map[string]any) error {
	if payload == nil {
		payload = map[string]any{}
	}
	if r.Ten != nil && r.Ten.Assisting {
		payload["via"] = "Syltech"
	}
	var actor *string
	if r.User != nil {
		actor = &r.User.ID
	}
	if r := []rune(label); len(r) > 120 {
		label = string(r[:120])
	}
	_, err := s.DB.Exec(r.Context(), `INSERT INTO audit_auditlog (action, actor_id, isp_id, target_type, target_id, target_label,
		payload, ip_address, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, '')::inet, now())`,
		action, actor, isp, targetType, targetID, label, payload, r.ip)
	return err
}
