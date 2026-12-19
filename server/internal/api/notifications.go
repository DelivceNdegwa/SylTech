package api

// The bell: an ISP's alerts, newest first (apps/notifications/api.py). The unread count is on every dashboard page
// and polled; it's read from a partial index of only the unread rows, capped at 100 (the badge shows 99+), so it
// needs no cache and is never stale.

import (
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"syltech/internal/messages"
)

func (s *Server) notificationRoutes() {
	s.handle("GET /notifications", ispAuth, s.listNotifications)
	s.handle("GET /notifications/unread", ispAuth, func(r *Request) (int, any, error) {
		t, err := s.tenant(r)
		if err != nil {
			return 0, nil, err
		}
		n, err := s.unread(r, t.ISP.ID)
		return 200, map[string]int{"unread": n}, err
	})
	s.handle("POST /notifications/read", ispAuth, s.markRead)
	s.handle("GET /notifications/prefs", ispAuth, s.notifyPrefs)
	s.handle("PUT /notifications/prefs", ispAuth, s.saveNotifyPrefs)
}

func (s *Server) unread(r *Request, isp string) (int, error) {
	var n int
	err := s.DB.QueryRow(r.Context(), `SELECT count(*) FROM (SELECT 1 FROM notifications_notification
		WHERE isp_id = $1 AND read_at IS NULL LIMIT 100) u`, isp).Scan(&n)
	return n, err
}

// queryInt reads an optional whole number from the query string, between lo and hi.
func (r *Request) queryInt(name string, def, lo, hi int) (int, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, invalid(name, "Input should be a valid integer, unable to parse string as an integer")
	}
	if n < lo {
		return 0, invalid(name, "Input should be greater than or equal to "+strconv.Itoa(lo))
	}
	if n > hi {
		return 0, invalid(name, "Input should be less than or equal to "+strconv.Itoa(hi))
	}
	return n, nil
}

func (r *Request) queryBool(name string) bool {
	switch strings.ToLower(r.URL.Query().Get(name)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

type notificationOut struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Link     string `json:"link"`
	Created  Time   `json:"created_at"`
	Read     *Time  `json:"read_at"`
}

// listNotifications: keyset pages on the id, so any depth costs the same.
func (s *Server) listNotifications(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	limit, err := r.queryInt("limit", 20, 1, 50)
	if err != nil {
		return 0, nil, err
	}
	before, err := r.queryInt("before", 0, 0, 1<<62)
	if err != nil {
		return 0, nil, err
	}
	var beforeArg *int
	if before > 0 {
		beforeArg = &before
	}
	rows, err := s.DB.Query(r.Context(), `SELECT id, kind, severity, title, body, link, created_at, read_at
		FROM notifications_notification WHERE isp_id = $1 AND ($2::bigint IS NULL OR id < $2) AND (NOT $3 OR read_at IS NULL)
		ORDER BY id DESC LIMIT $4`, t.ISP.ID, beforeArg, r.queryBool("unread"), limit+1)
	if err != nil {
		return 0, nil, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (notificationOut, error) {
		var n notificationOut
		var created pgxTime
		var read *pgxTime
		err := row.Scan(&n.ID, &n.Kind, &n.Severity, &n.Title, &n.Body, &n.Link, &created, &read)
		n.Created = Time(created)
		if read != nil {
			rt := Time(*read)
			n.Read = &rt
		}
		return n, err
	})
	if err != nil {
		return 0, nil, err
	}
	var next *int64
	if len(items) > limit {
		items = items[:limit]
		next = &items[limit-1].ID
	}
	count, err := s.unread(r, t.ISP.ID)
	return 200, map[string]any{"items": items, "next": next, "unread": count}, err
}

func (s *Server) markRead(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		IDs []int64 `json:"ids"`
		All bool    `json:"all"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if len(in.IDs) > 100 {
		return 0, nil, invalid("ids", "List should have at most 100 items after validation")
	}
	if in.All {
		_, err = s.DB.Exec(r.Context(), `UPDATE notifications_notification SET read_at = now() WHERE isp_id = $1 AND read_at IS NULL`, t.ISP.ID)
	} else if len(in.IDs) > 0 {
		_, err = s.DB.Exec(r.Context(), `UPDATE notifications_notification SET read_at = now()
			WHERE isp_id = $1 AND read_at IS NULL AND id = ANY($2)`, t.ISP.ID, in.IDs)
	}
	if err != nil {
		return 0, nil, err
	}
	n, err := s.unread(r, t.ISP.ID)
	return 200, map[string]int{"unread": n}, err
}

var roleWho = map[string]string{"owner": "owner", "admin": "admins", "technician": "technicians", "support": "support", "finance": "finance"}

func prefsOut(raw []byte) map[string]any {
	cur := messages.Prefs(raw)
	events := make([]map[string]any, 0, len(messages.EventOrder))
	for _, k := range messages.EventOrder {
		var who []string
		for _, role := range messages.EventRoles(k) {
			who = append(who, roleWho[role])
		}
		events = append(events, map[string]any{"key": k, "label": messages.EventLabels[k], "who": strings.Join(who, ", "), "email": cur[k]})
	}
	return map[string]any{"events": events, "customer_email": cur["customer_email"]}
}

func (s *Server) notifyPrefs(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	return 200, prefsOut(t.ISP.NotifyPrefs), nil
}

func (s *Server) saveNotifyPrefs(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Email map[string]bool `json:"email"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if in.Email == nil {
		return 0, nil, invalid("email", "Field required")
	}
	cur := messages.Prefs(t.ISP.NotifyPrefs)
	changed := false
	for k, v := range in.Email {
		if _, known := cur[k]; known && cur[k] != v {
			cur[k], changed = v, true
		}
	}
	if changed {
		if _, err := s.DB.Exec(r.Context(), `UPDATE tenancy_isp SET notify_prefs = $2, updated_at = now() WHERE id = $1`, t.ISP.ID, cur); err != nil {
			return 0, nil, err
		}
		if err := s.auditTarget(r, "isp.notify_prefs", &t.ISP.ID, "ISP", t.ISP.ID, t.ISP.Name, toAny(cur)); err != nil {
			return 0, nil, err
		}
		raw, _ := jsonMarshal(cur)
		t.ISP.NotifyPrefs = raw
	}
	return 200, prefsOut(t.ISP.NotifyPrefs), nil
}
