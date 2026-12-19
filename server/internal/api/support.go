package api

// Tickets (apps/support): an ISP's customer tickets (/tickets), the ISP's own requests to Syltech
// (/isp/support) and Syltech's inbox for them (/platform/inbox). Staff are told by email in the same transaction
// as the change, so a rolled-back change never mails anyone.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"syltech/internal/messages"
)

var (
	ticketStatuses = set("open", "in_progress", "resolved")
	ticketKinds    = set("no_internet", "slow", "payment", "device", "install", "other")
	priorities     = set("low", "normal", "high")
	priorityLabels = map[string]string{"low": "Low", "normal": "Normal", "high": "High"}
	statusWords    = map[string]string{"open": "Reopened", "in_progress": "Marked as being worked on", "resolved": "Resolved"}

	ptCategoryLabels = map[string]string{"routers": "Routers and network", "payments": "Payments and M-Pesa", "sms": "SMS",
		"billing": "Syltech bill", "account": "Account and access", "other": "Something else"}
	ptStatusLabels = map[string]string{"open": "Open", "in_progress": "Being worked on", "waiting": "Waiting for the ISP",
		"resolved": "Resolved"}
	ptTeamLabels = map[string]string{"support": "Customer support", "network_admin": "Network", "tech": "Tech", "finance": "Finance"}
	// where a new request goes first, by what it's about (support can always forward)
	ptTeamFor = map[string]string{"routers": "network_admin", "payments": "tech", "sms": "tech", "billing": "finance",
		"account": "support", "other": "support"}
)

func label(labels map[string]string, v string) string {
	if l, ok := labels[v]; ok {
		return l
	}
	return v
}

func (s *Server) supportRoutes() {
	s.handle("GET /tickets", ispAuth, s.listTickets)
	s.handle("POST /tickets", ispAuth, s.openTicket)
	s.handle("GET /tickets/stats", ispAuth, s.ticketStats)
	s.handle("GET /tickets/team/members", ispAuth, s.ticketTeam)
	s.handle("GET /tickets/{id}", ispAuth, s.getTicket)
	s.handle("PATCH /tickets/{id}", ispAuth, s.updateTicket)
	s.handle("POST /tickets/{id}/notes", ispAuth, s.addTicketNote)

	s.handle("GET /isp/support", ispAuth, s.myRequests)
	s.handle("POST /isp/support", ispAuth, s.openRequest)
	s.handle("GET /isp/support/{id}", ispAuth, s.myRequest)
	s.handle("POST /isp/support/{id}/reply", ispAuth, s.replyRequest)

	s.handle("GET /platform/inbox", platAuth, s.inbox)
	s.handle("GET /platform/inbox/stats", platAuth, s.inboxStats)
	s.handle("GET /platform/inbox/{id}", platAuth, s.inboxTicket)
	s.handle("POST /platform/inbox/{id}/reply", platAuth, s.staffReply)
	s.handle("PATCH /platform/inbox/{id}", platAuth, s.updateInboxTicket)
}

// ---- small readers ---------------------------------------------------------------------------------------------

func pathInt(r *Request, field string) (int64, error) {
	n, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, invalid("path."+field, "Input should be a valid integer, unable to parse string as an integer")
	}
	return n, nil
}

func (r *Request) queryInt64(name string) (*int64, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return nil, invalid(name, "Input should be a valid integer, unable to parse string as an integer")
	}
	return &n, nil
}

func (r *Request) queryChoice(name, def string, ok roles) (string, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	if !ok[v] {
		return "", invalid(name, "Input should be one of the listed values")
	}
	return v, nil
}

func checkText(field string, v *string, required bool, lo, hi int) error {
	if v == nil {
		if required {
			return invalid(field, "Field required")
		}
		return nil
	}
	switch n := len([]rune(*v)); {
	case n < lo:
		return invalid(field, fmt.Sprintf("String should have at least %d characters", lo))
	case n > hi:
		return invalid(field, fmt.Sprintf("String should have at most %d characters", hi))
	}
	return nil
}

func checkChoice(field string, v *string, ok roles) error {
	if v != nil && !ok[*v] {
		return invalid(field, "Input should be one of the listed values")
	}
	return nil
}

func orDefault(v *string, def string) string {
	if v == nil {
		return def
	}
	return *v
}

// who: a person's name as staff see it.
const whoSQL = `COALESCE(NULLIF(%s.full_name, ''), %s.email, '')`

// ---- customer tickets ---------------------------------------------------------------------------------------------

type ticketOut struct {
	ID           int64   `json:"id"`
	Title        string  `json:"title"`
	Category     string  `json:"category"`
	Priority     string  `json:"priority"`
	Status       string  `json:"status"`
	Contact      string  `json:"contact"`
	SubscriberID *string `json:"subscriber_id"`
	Subscriber   string  `json:"subscriber"`
	RouterID     *string `json:"router_id"`
	Router       string  `json:"router"`
	Assignee     string  `json:"assignee"`
	Created      Time    `json:"created_at"`
	Updated      Time    `json:"updated_at"`
	Resolved     any     `json:"resolved_at"`
	Description  *string `json:"description,omitempty"`
	Notes        any     `json:"notes,omitempty"`
}

type note struct {
	ID      int64  `json:"id"`
	Body    string `json:"body"`
	Kind    string `json:"kind"`
	Author  string `json:"author"`
	Created Time   `json:"created_at"`
	FromISP *bool  `json:"from_isp,omitempty"`
}

const ticketFrom = ` FROM support_ticket t LEFT JOIN subscribers_subscriber s ON s.id = t.subscriber_id
	LEFT JOIN routers_router r ON r.id = t.router_id LEFT JOIN accounts_user u ON u.id = t.assignee_id `

const ticketSelect = `SELECT t.id, t.title, t.category, t.priority, t.status, t.contact, t.subscriber_id::text,
	COALESCE(NULLIF(s.full_name, ''), NULLIF(s.username, ''), NULLIF(s.phone, ''), s.mac_address, ''),
	t.router_id::text, COALESCE(r.name, ''), COALESCE(NULLIF(u.full_name, ''), u.email, ''), t.created_at, t.updated_at,
	t.resolved_at, t.description` + ticketFrom

// $1 isp, $2 unresolved only, $3 status, $4 category, $5 customer, $6 search (a LIKE pattern), $7 ticket number
const ticketWhere = `WHERE t.isp_id = $1 AND (NOT $2::boolean OR t.status <> 'resolved') AND ($3::text IS NULL OR t.status = $3)
	AND ($4::text IS NULL OR t.category = $4) AND ($5::uuid IS NULL OR t.subscriber_id = $5)
	AND ($6::text IS NULL OR t.title ILIKE $6 OR s.full_name ILIKE $6 OR s.phone ILIKE $6 OR t.id = $7) `

func scanStaffTicket(row pgx.CollectableRow) (*ticketOut, error) {
	t := &ticketOut{}
	var created, updated time.Time
	var resolved *time.Time
	var desc string
	err := row.Scan(&t.ID, &t.Title, &t.Category, &t.Priority, &t.Status, &t.Contact, &t.SubscriberID, &t.Subscriber,
		&t.RouterID, &t.Router, &t.Assignee, &created, &updated, &resolved, &desc)
	t.Created, t.Updated, t.Resolved, t.Description = Time(created), Time(updated), optTime(resolved), &desc
	return t, err
}

func (s *Server) listTickets(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	q := r.URL.Query()
	status, err := r.queryChoice("status", "unresolved", set("open", "in_progress", "resolved", "unresolved", "all"))
	if err != nil {
		return 0, nil, err
	}
	var exact, category, sub, like, number any
	if status != "unresolved" && status != "all" {
		exact = status
	}
	if c, err := r.queryChoice("category", "", ticketKinds); err != nil {
		return 0, nil, err
	} else if c != "" {
		category = c
	}
	if v := q.Get("subscriber_id"); v != "" {
		if !isUUID(v) {
			return 0, nil, invalid("subscriber_id", "Input should be a valid UUID")
		}
		sub = v
	}
	if term := q.Get("q"); term != "" {
		if len([]rune(term)) > 60 {
			return 0, nil, invalid("q", "String should have at most 60 characters")
		}
		term = strings.TrimSpace(term)
		like = "%" + likeEscape(term) + "%"
		if n, err := strconv.ParseInt(strings.TrimLeft(term, "#"), 10, 64); err == nil && n >= 0 {
			number = n
		}
	}
	before, err := r.queryInt64("before")
	if err != nil {
		return 0, nil, err
	}
	page, err := r.queryInt("page", 0, 1, 10000)
	if err != nil {
		return 0, nil, err
	}
	limit, err := r.queryInt("limit", 25, 1, 100)
	if err != nil {
		return 0, nil, err
	}
	args := []any{t.ISP.ID, status == "unresolved", exact, category, sub, like, number}
	out := map[string]any{"next": nil, "total": nil, "page": nil}
	var rows pgx.Rows
	if page > 0 { // numbered pages for the table view; the count is per ISP, so it stays small
		var total int
		if err := s.DB.QueryRow(r.Context(), `SELECT count(*)`+ticketFrom+ticketWhere, args...).Scan(&total); err != nil {
			return 0, nil, err
		}
		out["total"], out["page"] = total, page
		rows, err = s.DB.Query(r.Context(), ticketSelect+ticketWhere+`ORDER BY t.id DESC LIMIT $8 OFFSET $9`,
			append(args, limit, (page-1)*limit)...)
	} else {
		rows, err = s.DB.Query(r.Context(), ticketSelect+ticketWhere+`AND ($8::bigint IS NULL OR t.id < $8) ORDER BY t.id DESC LIMIT $9`,
			append(args, before, limit+1)...)
	}
	if err != nil {
		return 0, nil, err
	}
	items, err := pgx.CollectRows(rows, scanStaffTicket)
	if err != nil {
		return 0, nil, err
	}
	if page == 0 && len(items) > limit {
		items = items[:limit]
		out["next"] = items[limit-1].ID
	}
	for _, x := range items {
		x.Description = nil
	}
	if items == nil {
		items = []*ticketOut{}
	}
	out["items"] = items
	return 200, out, nil
}

func (s *Server) ticketDetail(ctx context.Context, isp string, id int64) (*ticketOut, error) {
	rows, err := s.DB.Query(ctx, ticketSelect+`WHERE t.isp_id = $1 AND t.id = $2`, isp, id)
	if err != nil {
		return nil, err
	}
	t, err := pgx.CollectExactlyOneRow(rows, scanStaffTicket)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("Ticket not found.")
	}
	if err != nil {
		return nil, err
	}
	rows, err = s.DB.Query(ctx, `SELECT n.id, n.body, n.kind, COALESCE(NULLIF(u.full_name, ''), u.email, 'Syltech'), n.created_at
		FROM support_ticketnote n LEFT JOIN accounts_user u ON u.id = n.author_id WHERE n.ticket_id = $1 ORDER BY n.id LIMIT 200`, id)
	if err != nil {
		return nil, err
	}
	notes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (note, error) {
		var n note
		var at time.Time
		err := row.Scan(&n.ID, &n.Body, &n.Kind, &n.Author, &at)
		n.Created = Time(at)
		return n, err
	})
	if notes == nil {
		notes = []note{}
	}
	t.Notes = notes
	return t, err
}

func (s *Server) getTicket(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	id, err := pathInt(r, "ticket_id")
	if err != nil {
		return 0, nil, err
	}
	x, err := s.ticketDetail(r.Context(), t.ISP.ID, id)
	return 200, x, err
}

func (s *Server) openTicket(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Title, Description, Category, Priority, SubscriberID, RouterID, Contact *string
	}
	var raw map[string]json.RawMessage
	if err := r.decode(&raw); err != nil {
		return 0, nil, err
	}
	for k, dst := range map[string]**string{"title": &in.Title, "description": &in.Description, "category": &in.Category,
		"priority": &in.Priority, "subscriber_id": &in.SubscriberID, "router_id": &in.RouterID, "contact": &in.Contact} {
		if v, ok := raw[k]; ok && string(v) != "null" {
			if err := json.Unmarshal(v, dst); err != nil {
				return 0, nil, invalid(k, "Input should be a valid string")
			}
		}
	}
	for _, err := range []error{checkText("title", in.Title, true, 3, 140), checkText("description", in.Description, false, 0, 4000),
		checkChoice("category", in.Category, ticketKinds), checkChoice("priority", in.Priority, priorities),
		checkText("contact", in.Contact, false, 0, 40)} {
		if err != nil {
			return 0, nil, err
		}
	}
	for field, v := range map[string]*string{"subscriber_id": in.SubscriberID, "router_id": in.RouterID} {
		if v != nil && !isUUID(*v) {
			return 0, nil, invalid(field, "Input should be a valid UUID")
		}
	}
	routerID := in.RouterID
	if in.SubscriberID != nil {
		var subRouter *string
		err := s.DB.QueryRow(r.Context(), `SELECT router_id::text FROM subscribers_subscriber WHERE isp_id = $1 AND id = $2`,
			t.ISP.ID, *in.SubscriberID).Scan(&subRouter)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, Fail(400, "validation_error", "That customer isn't in your workspace.").With(map[string]any{"field": "subscriber_id"})
		}
		if err != nil {
			return 0, nil, err
		}
		if routerID == nil {
			routerID = subRouter
		}
	}
	if routerID != nil {
		var ok bool
		if err := s.DB.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM routers_router WHERE isp_id = $1 AND id = $2)`,
			t.ISP.ID, *routerID).Scan(&ok); err != nil {
			return 0, nil, err
		}
		if !ok {
			return 0, nil, Fail(400, "validation_error", "That router isn't in your workspace.").With(map[string]any{"field": "router_id"})
		}
	}
	var id int64
	if err := s.DB.QueryRow(r.Context(), `INSERT INTO support_ticket (title, description, category, priority, status, contact,
			created_at, updated_at, created_by_id, isp_id, router_id, subscriber_id)
		VALUES ($1, $2, $3, $4, 'open', $5, now(), now(), $6, $7, $8, $9) RETURNING id`,
		strings.TrimSpace(*in.Title), strings.TrimSpace(orDefault(in.Description, "")), orDefault(in.Category, "other"),
		orDefault(in.Priority, "normal"), strings.TrimSpace(orDefault(in.Contact, "")), r.User.ID, t.ISP.ID, routerID,
		in.SubscriberID).Scan(&id); err != nil {
		return 0, nil, err
	}
	x, err := s.ticketDetail(r.Context(), t.ISP.ID, id)
	return 201, x, err
}

func (s *Server) ticketStats(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	days, err := r.queryInt("days", 30, 1, 90)
	if err != nil {
		return 0, nil, err
	}
	since := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	var open, working, high, opened, resolved int
	var took *int64
	if err := s.DB.QueryRow(r.Context(), `SELECT count(*) FILTER (WHERE status = 'open'), count(*) FILTER (WHERE status = 'in_progress'),
			count(*) FILTER (WHERE status <> 'resolved' AND priority = 'high'), count(*) FILTER (WHERE created_at >= $2),
			count(*) FILTER (WHERE resolved_at >= $2),
			floor(extract(epoch FROM NULLIF(avg(resolved_at - created_at) FILTER (WHERE resolved_at >= $2), interval '0')))::bigint
		FROM support_ticket WHERE isp_id = $1`, t.ISP.ID, since).Scan(&open, &working, &high, &opened, &resolved, &took); err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(r.Context(), `SELECT category, count(*) FROM support_ticket WHERE isp_id = $1 AND created_at >= $2
		GROUP BY category ORDER BY count(*) DESC, category`, t.ISP.ID, since)
	if err != nil {
		return 0, nil, err
	}
	cats, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) {
		var c string
		var n int
		err := row.Scan(&c, &n)
		return map[string]any{"category": c, "n": n}, err
	})
	if cats == nil {
		cats = []map[string]any{}
	}
	return 200, map[string]any{"open": open, "in_progress": working, "high": high, "opened": opened, "resolved": resolved,
		"avg_resolve_s": took, "categories": cats}, err
}

func (s *Server) updateTicket(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	id, err := pathInt(r, "ticket_id")
	if err != nil {
		return 0, nil, err
	}
	var raw map[string]json.RawMessage
	if err := r.decode(&raw); err != nil {
		return 0, nil, err
	}
	str := func(k string) (*string, error) {
		v, ok := raw[k]
		if !ok || string(v) == "null" {
			return nil, nil
		}
		var x string
		if json.Unmarshal(v, &x) != nil {
			return nil, invalid(k, "Input should be a valid string")
		}
		return &x, nil
	}
	fields := map[string]*string{}
	for _, k := range []string{"status", "priority", "category", "title", "assignee_id", "note"} {
		v, err := str(k)
		if err != nil {
			return 0, nil, err
		}
		fields[k] = v
	}
	_, assigning := raw["assignee_id"]
	for _, err := range []error{checkChoice("status", fields["status"], ticketStatuses), checkChoice("priority", fields["priority"], priorities),
		checkChoice("category", fields["category"], ticketKinds), checkText("title", fields["title"], false, 3, 140),
		checkText("note", fields["note"], false, 0, 2000)} {
		if err != nil {
			return 0, nil, err
		}
	}
	assignee := fields["assignee_id"]
	if assignee != nil && !isUUID(*assignee) {
		return 0, nil, invalid("assignee_id", "Input should be a valid UUID")
	}
	noteText := strings.TrimSpace(orDefault(fields["note"], ""))
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		var old string
		err := q.QueryRow(r.Context(), `SELECT status FROM support_ticket WHERE isp_id = $1 AND id = $2 FOR UPDATE`, t.ISP.ID, id).Scan(&old)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("Ticket not found.")
		}
		if err != nil {
			return err
		}
		if assignee != nil {
			var member bool
			if err := q.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM tenancy_membership WHERE isp_id = $1 AND user_id = $2)`,
				t.ISP.ID, *assignee).Scan(&member); err != nil {
				return err
			}
			if !member {
				return Fail(400, "validation_error", "Assign it to someone on your team.").With(map[string]any{"field": "assignee_id"})
			}
		}
		var title *string
		if fields["title"] != nil {
			v := strings.TrimSpace(*fields["title"])
			title = &v
		}
		status := fields["status"]
		changed := status != nil && *status != old
		if _, err := q.Exec(r.Context(), `UPDATE support_ticket SET status = COALESCE($3, status), priority = COALESCE($4, priority),
				category = COALESCE($5, category), title = COALESCE($6, title),
				assignee_id = CASE WHEN $7 THEN $8::uuid ELSE assignee_id END,
				resolved_at = CASE WHEN NOT $9 THEN resolved_at WHEN $3 = 'resolved' THEN now() END, updated_at = now()
			WHERE id = $1 AND isp_id = $2`, id, t.ISP.ID, status, fields["priority"], fields["category"], title, assigning, assignee,
			changed); err != nil {
			return err
		}
		kind, body := "note", noteText
		if changed {
			kind, body = "status", statusWords[*status]
			if noteText != "" {
				body += ": " + noteText
			}
		}
		if body == "" {
			return nil
		}
		_, err = q.Exec(r.Context(), `INSERT INTO support_ticketnote (ticket_id, author_id, kind, body, created_at) VALUES ($1, $2, $3, $4, now())`,
			id, r.User.ID, kind, body)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	x, err := s.ticketDetail(r.Context(), t.ISP.ID, id)
	return 200, x, err
}

func (s *Server) addTicketNote(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	id, err := pathInt(r, "ticket_id")
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Body *string `json:"body"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if err := checkText("body", in.Body, true, 1, 2000); err != nil {
		return 0, nil, err
	}
	tag, err := s.DB.Exec(r.Context(), `WITH t AS (UPDATE support_ticket SET updated_at = now() WHERE isp_id = $1 AND id = $2 RETURNING id)
		INSERT INTO support_ticketnote (ticket_id, author_id, kind, body, created_at) SELECT t.id, $3, 'note', $4, now() FROM t`,
		t.ISP.ID, id, r.User.ID, strings.TrimSpace(*in.Body))
	if err != nil {
		return 0, nil, err
	}
	if tag.RowsAffected() == 0 {
		return 0, nil, notFound("Ticket not found.")
	}
	x, err := s.ticketDetail(r.Context(), t.ISP.ID, id)
	return 200, x, err
}

func (s *Server) ticketTeam(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(r.Context(), `SELECT m.user_id::text, COALESCE(NULLIF(u.full_name, ''), u.email) FROM tenancy_membership m
		JOIN accounts_user u ON u.id = m.user_id WHERE m.isp_id = $1 ORDER BY u.full_name, u.id LIMIT 100`, t.ISP.ID)
	if err != nil {
		return 0, nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) {
		var id, name string
		err := row.Scan(&id, &name)
		return map[string]any{"id": id, "name": name}, err
	})
	if out == nil {
		out = []map[string]any{}
	}
	return 200, out, err
}

// ---- requests to Syltech (both sides) ---------------------------------------------------------------------------

type requestOut struct {
	ID            int64   `json:"id"`
	Title         string  `json:"title"`
	Category      string  `json:"category"`
	CategoryLabel string  `json:"category_label"`
	Priority      string  `json:"priority"`
	Status        string  `json:"status"`
	StatusLabel   string  `json:"status_label"`
	Team          string  `json:"team"`
	TeamLabel     string  `json:"team_label"`
	ISP           string  `json:"isp"`
	ISPID         string  `json:"isp_id"`
	OpenedBy      string  `json:"opened_by"`
	Assignee      string  `json:"assignee"`
	AssigneeID    *string `json:"assignee_id"`
	Created       Time    `json:"created_at"`
	Updated       Time    `json:"updated_at"`
	Resolved      any     `json:"resolved_at"`

	description, phone, email, openerEmail string
	openerActive                           bool
	openerID                               *string
	context                                json.RawMessage
}

func (x *requestOut) detail(notes []note, staff bool) map[string]any {
	b, _ := json.Marshal(x)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	m["description"], m["context"], m["notes"] = x.description, x.context, notes
	if staff {
		m["isp_phone"], m["isp_email"] = x.phone, x.email
	}
	return m
}

const requestFrom = ` FROM support_platformticket p JOIN tenancy_isp i ON i.id = p.isp_id
	LEFT JOIN accounts_user o ON o.id = p.opened_by_id LEFT JOIN accounts_user a ON a.id = p.assignee_id `

const requestSelect = `SELECT p.id, p.title, p.category, p.priority, p.status, p.team, i.name, p.isp_id::text,
	COALESCE(NULLIF(o.full_name, ''), o.email, ''), COALESCE(NULLIF(a.full_name, ''), a.email, ''), p.assignee_id::text,
	p.created_at, p.updated_at, p.resolved_at, p.description, i.phone, i.email, COALESCE(o.email, ''), COALESCE(o.is_active, false),
	p.opened_by_id::text, p.context` + requestFrom

// $1 isp (the ISP's own view), $2 the team a staff member sees (NULL: everything) or $3 assigned to them, $4 only
// theirs, $5 team, $6 unresolved only, $7 status, $8 search (a LIKE pattern), $9 ticket number
const requestWhere = `WHERE ($1::uuid IS NULL OR p.isp_id = $1) AND ($2::text IS NULL OR p.team = $2 OR p.assignee_id = $3::uuid)
	AND (NOT $4::boolean OR p.assignee_id = $3::uuid) AND ($5::text IS NULL OR p.team = $5)
	AND (NOT $6::boolean OR p.status <> 'resolved') AND ($7::text IS NULL OR p.status = $7)
	AND ($8::text IS NULL OR p.title ILIKE $8 OR i.name ILIKE $8 OR p.id = $9) `

func scanRequest(row pgx.CollectableRow) (*requestOut, error) {
	x := &requestOut{}
	var created, updated time.Time
	var resolved *time.Time
	err := row.Scan(&x.ID, &x.Title, &x.Category, &x.Priority, &x.Status, &x.Team, &x.ISP, &x.ISPID, &x.OpenedBy, &x.Assignee,
		&x.AssigneeID, &created, &updated, &resolved, &x.description, &x.phone, &x.email, &x.openerEmail, &x.openerActive,
		&x.openerID, &x.context)
	x.Created, x.Updated, x.Resolved = Time(created), Time(updated), optTime(resolved)
	x.CategoryLabel, x.StatusLabel, x.TeamLabel = label(ptCategoryLabels, x.Category), label(ptStatusLabels, x.Status), label(ptTeamLabels, x.Team)
	return x, err
}

// requestPage: numbered pages (with a total) or a keyset page (next = the last id when there is more).
func (s *Server) requestPage(r *Request, args []any, defLimit int) (int, any, error) {
	before, err := r.queryInt64("before")
	if err != nil {
		return 0, nil, err
	}
	page, err := r.queryInt("page", 0, 1, 10000)
	if err != nil {
		return 0, nil, err
	}
	limit, err := r.queryInt("limit", defLimit, 1, 100)
	if err != nil {
		return 0, nil, err
	}
	out := map[string]any{"next": nil}
	var rows pgx.Rows
	if page > 0 {
		var total int
		if err := s.DB.QueryRow(r.Context(), `SELECT count(*)`+requestFrom+requestWhere, args...).Scan(&total); err != nil {
			return 0, nil, err
		}
		out["total"], out["page"] = total, page
		rows, err = s.DB.Query(r.Context(), requestSelect+requestWhere+`ORDER BY p.id DESC LIMIT $10 OFFSET $11`,
			append(args, limit, (page-1)*limit)...)
	} else {
		rows, err = s.DB.Query(r.Context(), requestSelect+requestWhere+`AND ($10::bigint IS NULL OR p.id < $10) ORDER BY p.id DESC LIMIT $11`,
			append(args, before, limit+1)...)
	}
	if err != nil {
		return 0, nil, err
	}
	items, err := pgx.CollectRows(rows, scanRequest)
	if err != nil {
		return 0, nil, err
	}
	if page == 0 && len(items) > limit {
		items = items[:limit]
		out["next"] = items[limit-1].ID
	}
	if items == nil {
		items = []*requestOut{}
	}
	out["items"] = items
	return 200, out, nil
}

func (s *Server) requestNotes(ctx context.Context, id int64, internal bool) ([]note, error) {
	rows, err := s.DB.Query(ctx, `SELECT n.id, n.kind, n.body, n.from_isp, COALESCE(NULLIF(u.full_name, ''), u.email, ''), n.created_at
		FROM support_platformticketnote n LEFT JOIN accounts_user u ON u.id = n.author_id
		WHERE n.ticket_id = $1 AND ($2 OR n.kind <> 'internal') ORDER BY n.id LIMIT 300`, id, internal)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (note, error) {
		var n note
		var at time.Time
		from := false
		err := row.Scan(&n.ID, &n.Kind, &n.Body, &from, &n.Author, &at)
		n.Created, n.FromISP = Time(at), &from
		return n, err
	})
	if out == nil {
		out = []note{}
	}
	return out, err
}

// emailStaff tells the team that owns a request (and support) by email, inside the change's transaction.
func (s *Server) emailStaff(ctx context.Context, q pgx.Tx, x *requestOut, subject, line string) error {
	teams := []string{x.Team, roleSupport, roleSuper}
	rows, err := q.Query(ctx, `SELECT email FROM accounts_user WHERE is_platform_admin AND is_active AND platform_role = ANY($1)
		ORDER BY email LIMIT 30`, teams)
	if err != nil {
		return err
	}
	to, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	subject = messages.Cut(subject, 200)
	for _, addr := range to {
		if _, err := messages.QueueEmail(ctx, q, messages.Email{To: addr, Subject: subject, Title: subject, Kind: "platform_ticket",
			Dedupe: fmt.Sprintf("pt:%d:%s", x.ID, subject),
			Lines:  []string{line, x.ISP + " · " + label(ptCategoryLabels, x.Category) + " · " + label(priorityLabels, x.Priority) + " priority"},
			Button: &[2]string{"Open in the inbox", s.link(fmt.Sprintf("/platform/inbox?t=%d", x.ID))}}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) link(path string) string { return strings.TrimRight(s.Cfg.SiteURL, "/") + path }

// tellISP: an alert on the ISP's dashboard, and an email to whoever asked.
func (s *Server) tellISP(ctx context.Context, q pgx.Tx, x *requestOut, body string) error {
	path := fmt.Sprintf("/tickets/syltech?t=%d", x.ID)
	title := "Syltech replied: " + x.Title
	if err := messages.Notify(ctx, q, s.Cfg.SiteURL, messages.Notification{ISP: x.ISPID, Kind: "support_reply", Link: path,
		Title: title, Body: messages.Cut(body, 280)}); err != nil {
		return err
	}
	if x.openerID == nil || !x.openerActive {
		return nil
	}
	var n int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM support_platformticketnote WHERE ticket_id = $1`, x.ID).Scan(&n); err != nil {
		return err
	}
	_, err := messages.QueueEmail(ctx, q, messages.Email{To: x.openerEmail, Kind: "support_reply", ISP: &x.ISPID, Subject: title,
		Title: title, Lines: []string{body}, Button: &[2]string{"See the conversation", s.link(path)}, Dedupe: fmt.Sprintf("ptr:%d:%d", x.ID, n)})
	return err
}

// ---- the ISP's side -----------------------------------------------------------------------------------------------

func (s *Server) myRequests(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	status, err := r.queryChoice("status", "open", set("open", "resolved", "all"))
	if err != nil {
		return 0, nil, err
	}
	var exact any
	if status == "resolved" {
		exact = status
	}
	return s.requestPage(r, []any{t.ISP.ID, nil, nil, false, nil, status == "open", exact, nil, nil}, 25)
}

func (s *Server) request(ctx context.Context, q pgx.Tx, isp *string, scope []any, id int64, lock bool) (*requestOut, error) {
	var db interface {
		Query(context.Context, string, ...any) (pgx.Rows, error)
	} = s.DB
	if q != nil {
		db = q
	}
	where := requestByID
	if lock {
		where = requestByIDLocked
	}
	rows, err := db.Query(ctx, requestSelect+string(where), append([]any{isp}, append(scope, id)...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectExactlyOneRow(rows, scanRequest)
}

// requestWhereID is SQL written in this file (typed constants), never text from a request.
type requestWhereID string

const (
	requestByID       requestWhereID = `WHERE ($1::uuid IS NULL OR p.isp_id = $1) AND ($2::text IS NULL OR p.team = $2 OR p.assignee_id = $3::uuid) AND p.id = $4`
	requestByIDLocked requestWhereID = requestByID + ` FOR UPDATE OF p`
)

func (s *Server) mine(r *Request, id int64) (*Tenant, *requestOut, error) {
	t, err := s.tenant(r)
	if err != nil {
		return nil, nil, err
	}
	x, err := s.request(r.Context(), nil, &t.ISP.ID, []any{nil, nil}, id, false)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, notFound("No such request.")
	}
	return t, x, err
}

func (s *Server) myRequest(r *Request) (int, any, error) {
	id, err := pathInt(r, "ticket_id")
	if err != nil {
		return 0, nil, err
	}
	_, x, err := s.mine(r, id)
	if err != nil {
		return 0, nil, err
	}
	notes, err := s.requestNotes(r.Context(), id, false)
	if err != nil {
		return 0, nil, err
	}
	return 200, x.detail(notes, false), nil
}

func (s *Server) openRequest(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Title       *string         `json:"title"`
		Description *string         `json:"description"`
		Category    *string         `json:"category"`
		Priority    *string         `json:"priority"`
		Context     json.RawMessage `json:"context"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	for _, err := range []error{checkText("title", in.Title, true, 4, 140), checkText("description", in.Description, false, 0, 4000),
		checkChoice("category", in.Category, set("routers", "payments", "sms", "billing", "account", "other")),
		checkChoice("priority", in.Priority, priorities)} {
		if err != nil {
			return 0, nil, err
		}
	}
	ctxJSON := []byte("{}")
	if len(in.Context) > 0 && string(in.Context) != "null" {
		var obj map[string]any
		if json.Unmarshal(in.Context, &obj) != nil {
			return 0, nil, invalid("context", "Input should be a valid dictionary")
		}
		if b, _ := json.Marshal(obj); len(b) <= 4000 { // kept small: e.g. the SMS provider test that failed
			ctxJSON = b
		}
	}
	if err := r.limit("pticket", t.ISP.ID, 20, time.Hour); err != nil {
		return 0, nil, err
	}
	category := orDefault(in.Category, "other")
	desc := orDefault(in.Description, "")
	var x *requestOut
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		var id int64
		if err := q.QueryRow(r.Context(), `INSERT INTO support_platformticket (title, description, category, priority, status, team, context,
				created_at, updated_at, isp_id, opened_by_id)
			VALUES ($1, $2, $3, $4, 'open', $5, $6, now(), now(), $7, $8) RETURNING id`,
			strings.TrimSpace(*in.Title), strings.TrimSpace(desc), category, orDefault(in.Priority, "normal"), ptTeamFor[category],
			ctxJSON, t.ISP.ID, r.User.ID).Scan(&id); err != nil {
			return err
		}
		var err error
		if x, err = s.request(r.Context(), q, &t.ISP.ID, []any{nil, nil}, id, false); err != nil {
			return err
		}
		if err := s.auditIn(r, q, "support.platform_ticket_opened", &t.ISP.ID, "PlatformTicket", strconv.FormatInt(id, 10), x.Title, nil); err != nil {
			return err
		}
		line := messages.Cut(desc, 500)
		if line == "" {
			line = x.Title
		}
		return s.emailStaff(r.Context(), q, x, "New request from "+t.ISP.Name+": "+x.Title, line)
	})
	if err != nil {
		return 0, nil, err
	}
	return 201, x.detail([]note{}, false), nil
}

func replyBody(r *Request, staff bool) (string, bool, error) {
	var in struct {
		Body     *string `json:"body"`
		Internal bool    `json:"internal"`
	}
	if err := r.decode(&in); err != nil {
		return "", false, err
	}
	if err := checkText("body", in.Body, true, 1, 4000); err != nil {
		return "", false, err
	}
	return *in.Body, staff && in.Internal, nil
}

func (s *Server) replyRequest(r *Request) (int, any, error) {
	id, err := pathInt(r, "ticket_id")
	if err != nil {
		return 0, nil, err
	}
	body, _, err := replyBody(r, false)
	if err != nil {
		return 0, nil, err
	}
	t, x, err := s.mine(r, id)
	if err != nil {
		return 0, nil, err
	}
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		if _, err := q.Exec(r.Context(), `INSERT INTO support_platformticketnote (ticket_id, author_id, from_isp, kind, body, created_at)
			VALUES ($1, $2, true, 'reply', $3, now())`, id, r.User.ID, strings.TrimSpace(body)); err != nil {
			return err
		}
		// their answer, or "it's back": the request is live again
		if _, err := q.Exec(r.Context(), `UPDATE support_platformticket SET updated_at = now(),
				resolved_at = CASE WHEN status IN ('waiting', 'resolved') THEN NULL ELSE resolved_at END,
				status = CASE WHEN status IN ('waiting', 'resolved') THEN 'open' ELSE status END WHERE id = $1`, id); err != nil {
			return err
		}
		return s.emailStaff(r.Context(), q, x, t.ISP.Name+" replied: "+x.Title, messages.Cut(body, 500))
	})
	if err != nil {
		return 0, nil, err
	}
	return s.myRequest(r)
}

// ---- Syltech's inbox ----------------------------------------------------------------------------------------------

// scope: what a staff member sees. Super admins and customer support see everything; the other teams see their
// team's queue and anything assigned to them.
func inboxScope(u *User) []any {
	if role := u.role(); role != roleSuper && role != roleSupport {
		return []any{role, u.ID}
	}
	return []any{nil, u.ID}
}

func (s *Server) inbox(r *Request) (int, any, error) {
	team, err := r.queryChoice("team", "all", set("all", "support", "network_admin", "tech", "finance", "mine"))
	if err != nil {
		return 0, nil, err
	}
	status, err := r.queryChoice("status", "active", set("active", "open", "in_progress", "waiting", "resolved", "all"))
	if err != nil {
		return 0, nil, err
	}
	term := r.URL.Query().Get("q")
	if len([]rune(term)) > 80 {
		return 0, nil, invalid("q", "String should have at most 80 characters")
	}
	var teamArg, exact, like, number any
	if team != "all" && team != "mine" {
		teamArg = team
	}
	if status != "active" && status != "all" {
		exact = status
	}
	if term = strings.TrimSpace(term); term != "" {
		like = "%" + likeEscape(term) + "%"
		if n, err := strconv.ParseInt(term, 10, 64); err == nil && n >= 0 {
			number = n
		}
	}
	return s.requestPage(r, append([]any{nil}, append(inboxScope(r.User), team == "mine", teamArg, status == "active", exact, like, number)...), 30)
}

func (s *Server) inboxStats(r *Request) (int, any, error) {
	sc := inboxScope(r.User)
	rows, err := s.DB.Query(r.Context(), `SELECT p.team, count(*), count(*) FILTER (WHERE p.assignee_id = $2::uuid),
			count(*) FILTER (WHERE p.assignee_id IS NULL)
		FROM support_platformticket p WHERE p.status <> 'resolved' AND ($1::text IS NULL OR p.team = $1 OR p.assignee_id = $2::uuid)
		GROUP BY p.team`, sc...)
	if err != nil {
		return 0, nil, err
	}
	byTeam := map[string]int{}
	active, mine, unassigned := 0, 0, 0
	for rows.Next() {
		var team string
		var n, m, u int
		if err := rows.Scan(&team, &n, &m, &u); err != nil {
			rows.Close()
			return 0, nil, err
		}
		byTeam[team] = n
		active, mine, unassigned = active+n, mine+m, unassigned+u
	}
	rows.Close()
	role := r.User.role()
	return 200, map[string]any{"active": active, "by_team": byTeam, "mine": mine, "unassigned": unassigned, "role": role,
		"can_forward": role == roleSuper || role == roleSupport}, rows.Err()
}

func (s *Server) staffTicket(ctx context.Context, q pgx.Tx, u *User, id int64, lock bool) (*requestOut, error) {
	x, err := s.request(ctx, q, nil, inboxScope(u), id, lock)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("No such ticket, or it's with another team.")
	}
	return x, err
}

func (s *Server) inboxTicket(r *Request) (int, any, error) {
	id, err := pathInt(r, "ticket_id")
	if err != nil {
		return 0, nil, err
	}
	x, err := s.staffTicket(r.Context(), nil, r.User, id, false)
	if err != nil {
		return 0, nil, err
	}
	notes, err := s.requestNotes(r.Context(), id, true)
	if err != nil {
		return 0, nil, err
	}
	return 200, x.detail(notes, true), nil
}

func (s *Server) staffReply(r *Request) (int, any, error) {
	id, err := pathInt(r, "ticket_id")
	if err != nil {
		return 0, nil, err
	}
	body, internal, err := replyBody(r, true)
	if err != nil {
		return 0, nil, err
	}
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		x, err := s.staffTicket(r.Context(), q, r.User, id, true)
		if err != nil {
			return err
		}
		kind := "reply"
		if internal {
			kind = "internal"
		}
		if _, err := q.Exec(r.Context(), `INSERT INTO support_platformticketnote (ticket_id, author_id, from_isp, kind, body, created_at)
			VALUES ($1, $2, false, $3, $4, now())`, id, r.User.ID, kind, strings.TrimSpace(body)); err != nil {
			return err
		}
		// whoever answers first owns it; a reply the ISP sees means someone is on it
		if _, err := q.Exec(r.Context(), `UPDATE support_platformticket SET updated_at = now(), assignee_id = COALESCE(assignee_id, $2),
				status = CASE WHEN NOT $3 AND status = 'open' THEN 'in_progress' ELSE status END WHERE id = $1`,
			id, r.User.ID, internal); err != nil {
			return err
		}
		if internal {
			return nil
		}
		return s.tellISP(r.Context(), q, x, body)
	})
	if err != nil {
		return 0, nil, err
	}
	return s.inboxTicket(r)
}

func (s *Server) updateInboxTicket(r *Request) (int, any, error) {
	id, err := pathInt(r, "ticket_id")
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Status, Team, Priority, Assign *string
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	for _, err := range []error{checkChoice("status", in.Status, set("open", "in_progress", "waiting", "resolved")),
		checkChoice("team", in.Team, set("support", "network_admin", "tech", "finance")), checkChoice("priority", in.Priority, priorities),
		checkChoice("assign", in.Assign, set("me", "nobody"))} {
		if err != nil {
			return 0, nil, err
		}
	}
	role, me := r.User.role(), r.User.FullName
	if me == "" {
		me = r.User.Email
	}
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		x, err := s.staffTicket(r.Context(), q, r.User, id, true)
		if err != nil {
			return err
		}
		var events []string
		team, assignee, status, priority := x.Team, x.AssigneeID, x.Status, x.Priority
		if in.Team != nil && *in.Team != team {
			if role != roleSuper && role != roleSupport && *in.Team != roleSupport {
				return Fail(403, "permission_denied", "Only customer support forwards tickets. You can hand it back to support.")
			}
			events = append(events, "Forwarded to "+label(ptTeamLabels, *in.Team))
			team, assignee = *in.Team, nil
		}
		resolvedChange := false
		if in.Status != nil && *in.Status != status {
			events = append(events, "Status: "+label(ptStatusLabels, *in.Status))
			status, resolvedChange = *in.Status, true
		}
		if in.Priority != nil && *in.Priority != priority {
			events = append(events, "Priority: "+*in.Priority)
			priority = *in.Priority
		}
		if in.Assign != nil && *in.Assign == "me" && (assignee == nil || *assignee != r.User.ID) {
			events = append(events, "Taken by "+me)
			assignee = &r.User.ID
		} else if in.Assign != nil && *in.Assign == "nobody" && assignee != nil {
			events = append(events, "Unassigned")
			assignee = nil
		}
		if len(events) == 0 {
			return nil
		}
		body := strings.Join(events, ". ")
		if _, err := q.Exec(r.Context(), `UPDATE support_platformticket SET team = $2, assignee_id = $3, status = $4::text, priority = $5,
				resolved_at = CASE WHEN NOT $6 THEN resolved_at WHEN $4::text = 'resolved' THEN now() END, updated_at = now() WHERE id = $1`,
			id, team, assignee, status, priority, resolvedChange); err != nil {
			return err
		}
		if _, err := q.Exec(r.Context(), `INSERT INTO support_platformticketnote (ticket_id, author_id, from_isp, kind, body, created_at)
			VALUES ($1, $2, false, 'event', $3, now())`, id, r.User.ID, body); err != nil {
			return err
		}
		if err := s.auditIn(r, q, "support.platform_ticket_changed", &x.ISPID, "PlatformTicket", strconv.FormatInt(id, 10), x.Title,
			map[string]any{"events": events}); err != nil {
			return err
		}
		x.Team = team
		if in.Team != nil {
			if err := s.emailStaff(r.Context(), q, x, "Forwarded to you: "+x.Title,
				me+" forwarded this ticket to "+label(ptTeamLabels, team)+"."); err != nil {
				return err
			}
		}
		if in.Status != nil && *in.Status == "resolved" {
			return s.tellISP(r.Context(), q, x, "We've marked this as resolved. Reply if it isn't.")
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return s.inboxTicket(r)
}
