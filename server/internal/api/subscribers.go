package api

// Customers (apps/subscribers/api.py): the list with its counts, adding, editing, pinning on the map, packages,
// switching off, PPPoE passwords, hotspot login codes, grouping several services of one person, and payment prompts.
// Every change marks the customer's routers out of date in the same transaction; syld's sync loop sends it.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"syltech/internal/billing"
	"syltech/internal/geo"
	"syltech/internal/messages"
	"syltech/internal/payments"
)

var (
	subWriteRoles  = []string{"owner", "admin", "support"}
	subLocateRoles = []string{"owner", "admin", "support", "technician"} // the installer sets it on site
	usernameRe     = regexp.MustCompile(`^[A-Za-z0-9._@-]{3,64}$`)
	subStates      = set("active", "expiring", "expired", "never", "disabled", "today")
)

const (
	expiringWithin   = 7 * 24 * time.Hour // the client's rule: flag PPPoE customers a week before expiry
	maxExpiryAhead   = 2 * 365 * 24 * time.Hour
	passwordAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789" // no 0 O o l I 1
)

func (s *Server) subscriberRoutes() {
	s.handle("GET /subscribers", ispAuth, s.listSubscribers)
	s.handle("POST /subscribers", ispAuth, s.createSubscriber)
	s.handle("GET /subscribers/{id}", ispAuth, s.getSubscriber)
	s.handle("PATCH /subscribers/{id}", ispAuth, s.updateSubscriber)
	s.handle("DELETE /subscribers/{id}", ispAuth, s.deleteSubscriber)
	s.handle("POST /subscribers/{id}/separate", ispAuth, s.separateSubscriber)
	s.handle("PUT /subscribers/{id}/location", ispAuth, s.locateSubscriber)
	s.handle("PUT /subscribers/{id}/expiry", ispAuth, s.setSubscriberExpiry)
	s.handle("POST /subscribers/{id}/package", ispAuth, s.assignSubscriberPackage)
	s.handle("POST /subscribers/{id}/disabled", ispAuth, s.setSubscriberDisabled)
	s.handle("POST /subscribers/{id}/password", ispAuth, s.subscriberPassword)
	s.handle("POST /subscribers/{id}/new-code", ispAuth, s.newSubscriberCode)
	s.handle("POST /subscribers/{id}/pay", ispAuth, s.subscriberPay)
}

// ---- reading -------------------------------------------------------------------------------------------------------

type subRow struct {
	ID, Kind, FullName, Phone, Email, Location string
	Lat, Lng                                   *float64
	County, Subcounty, Ward                    string
	LocatedAt                                  *time.Time
	RouterID, RouterName                       *string
	Username, MAC, Notes                       string
	PkgID, PkgName, PkgPrice, PkgKind          *string
	Expires                                    *time.Time
	Disabled                                   bool
	Created                                    time.Time
	Services                                   int
	AccountID, AccountName                     *string
	Credit, PasswordEnc                        string
	SyncError                                  string
	Changed, Synced                            *time.Time
}

const staffSubSelect = `SELECT s.id::text, s.kind, s.full_name, s.phone, s.email, s.location, s.latitude::float8, s.longitude::float8,
	s.county, s.subcounty, s.ward, s.located_at, s.router_id::text, r.name, s.username, s.mac_address, s.notes,
	p.id::text, p.name, p.price::text, p.kind, s.expires_at, s.is_disabled, s.created_at,
	CASE WHEN s.account_id IS NULL THEN 1 ELSE (SELECT count(*) FROM subscribers_subscriber x WHERE x.account_id = s.account_id) END,
	s.account_id::text, a.name, s.credit::text, s.password_enc, COALESCE(r.package_sync_error, ''), r.packages_changed_at, r.packages_synced_at
	FROM subscribers_subscriber s LEFT JOIN routers_router r ON r.id = s.router_id LEFT JOIN packages_package p ON p.id = s.package_id
	LEFT JOIN subscribers_customeraccount a ON a.id = s.account_id `

func scanSub(row pgx.CollectableRow) (*subRow, error) {
	x := &subRow{}
	err := row.Scan(&x.ID, &x.Kind, &x.FullName, &x.Phone, &x.Email, &x.Location, &x.Lat, &x.Lng, &x.County, &x.Subcounty, &x.Ward,
		&x.LocatedAt, &x.RouterID, &x.RouterName, &x.Username, &x.MAC, &x.Notes, &x.PkgID, &x.PkgName, &x.PkgPrice, &x.PkgKind,
		&x.Expires, &x.Disabled, &x.Created, &x.Services, &x.AccountID, &x.AccountName, &x.Credit, &x.PasswordEnc, &x.SyncError,
		&x.Changed, &x.Synced)
	return x, err
}

func subState(kind string, disabled bool, expires *time.Time, now time.Time) string {
	switch {
	case disabled:
		return "disabled"
	case expires == nil:
		return "never"
	case !expires.After(now):
		return "expired"
	case kind == "pppoe" && expires.Sub(now) <= expiringWithin:
		return "expiring"
	}
	return "active"
}

func (x *subRow) login() string {
	if x.Username != "" {
		return x.Username
	}
	return x.MAC
}

// label: what the activity log calls them (kept as it was, in case they are renamed or deleted later).
func (x *subRow) label() string {
	for _, v := range []string{x.FullName, x.Username, x.Email, x.Phone, x.MAC} {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func (x *subRow) out(now time.Time) map[string]any {
	var router, pkg any
	if x.RouterID != nil {
		router = map[string]any{"id": *x.RouterID, "name": deref(x.RouterName)}
	}
	if x.PkgID != nil {
		pkg = map[string]any{"id": *x.PkgID, "name": *x.PkgName, "price": *x.PkgPrice, "kind": *x.PkgKind}
	}
	return map[string]any{"id": x.ID, "kind": x.Kind, "full_name": x.FullName, "phone": x.Phone, "email": x.Email,
		"location": x.Location, "latitude": x.Lat, "longitude": x.Lng, "county": x.County, "subcounty": x.Subcounty, "ward": x.Ward,
		"located_at": optTime(x.LocatedAt), "router": router, "username": x.Username, "mac_address": x.MAC, "notes": x.Notes,
		"package": pkg, "expires_at": optTime(x.Expires), "state": subState(x.Kind, x.Disabled, x.Expires, now),
		"is_disabled": x.Disabled, "created_at": Time(x.Created), "services": x.Services}
}

func (s *Server) subOf(ctx context.Context, q pgx.Tx, isp, id string, lock bool) (*subRow, error) {
	if !isUUID(id) {
		return nil, invalid("path.sub_id", "Input should be a valid UUID")
	}
	var db interface {
		Query(context.Context, string, ...any) (pgx.Rows, error)
	} = s.DB
	where := `WHERE s.isp_id = $1 AND s.id = $2`
	if q != nil {
		db = q
		if lock {
			where = `WHERE s.isp_id = $1 AND s.id = $2 FOR UPDATE OF s`
		}
	}
	rows, err := db.Query(ctx, staffSubSelect+where, isp, id)
	if err != nil {
		return nil, err
	}
	x, err := pgx.CollectExactlyOneRow(rows, scanSub)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("Customer not found.")
	}
	return x, err
}

func (s *Server) subDetail(ctx context.Context, isp, id string) (map[string]any, error) {
	x, err := s.subOf(ctx, nil, isp, id, false)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out := x.out(now)
	rows, err := s.DB.Query(ctx, `SELECT x.package_name, x.price::text, x.starts_at, x.expires_at, x.source,
			COALESCE(NULLIF(u.full_name, ''), u.email, '')
		FROM subscribers_subscription x LEFT JOIN accounts_user u ON u.id = x.created_by_id
		WHERE x.subscriber_id = $1 ORDER BY x.starts_at DESC LIMIT 20`, x.ID)
	if err != nil {
		return nil, err
	}
	history, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) {
		var name, price, source, by string
		var start, end time.Time
		err := row.Scan(&name, &price, &start, &end, &source, &by)
		return map[string]any{"package_name": name, "price": price, "starts_at": Time(start), "expires_at": Time(end), "source": source,
			"created_by": by}, err
	})
	if err != nil {
		return nil, err
	}
	if history == nil {
		history = []map[string]any{}
	}
	out["history"] = history
	syncState := func(changed, synced *time.Time, syncErr string) string {
		switch {
		case synced == nil || (changed != nil && synced.Before(*changed)):
			return "pending"
		case syncErr != "":
			return "error"
		}
		return "synced"
	}
	switch {
	case x.RouterID == nil && x.Kind == "hotspot": // on every hotspot router: the worst of them
		rows, err := s.DB.Query(ctx, `SELECT packages_changed_at, packages_synced_at, package_sync_error FROM routers_router
			WHERE isp_id = $1 AND mode IN ('hotspot', 'both')`, isp)
		if err != nil {
			return nil, err
		}
		worst := "synced"
		for rows.Next() {
			var changed, synced *time.Time
			var e string
			if err := rows.Scan(&changed, &synced, &e); err != nil {
				rows.Close()
				return nil, err
			}
			if st := syncState(changed, synced, e); st == "error" || (st == "pending" && worst == "synced") {
				worst = st
			}
		}
		rows.Close()
		out["sync_state"], out["sync_error"] = worst, ""
	case x.RouterID != nil:
		out["sync_state"], out["sync_error"] = syncState(x.Changed, x.Synced, x.SyncError), x.SyncError
	default:
		out["sync_state"], out["sync_error"] = "n/a", ""
	}
	out["credit"], out["account"], out["siblings"], out["paybill"] = x.Credit, nil, []map[string]any{}, nil
	if x.AccountID != nil {
		rows, err := s.DB.Query(ctx, `SELECT s.id::text, s.kind, s.username, s.mac_address, COALESCE(p.name, ''), s.is_disabled, s.expires_at
			FROM subscribers_subscriber s LEFT JOIN packages_package p ON p.id = s.package_id
			WHERE s.account_id = $1 AND s.id <> $2 ORDER BY s.created_at LIMIT 20`, *x.AccountID, x.ID)
		if err != nil {
			return nil, err
		}
		siblings, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) {
			var id, kind, user, mac, pkg string
			var disabled bool
			var exp *time.Time
			err := row.Scan(&id, &kind, &user, &mac, &pkg, &disabled, &exp)
			login := user
			if kind == "hotspot" {
				login = strings.Join(nonEmpty(user, mac), " · ")
			}
			return map[string]any{"id": id, "kind": kind, "login": login, "package": pkg, "state": subState(kind, disabled, exp, now),
				"expires_at": optTime(exp)}, err
		})
		if err != nil {
			return nil, err
		}
		if siblings == nil {
			siblings = []map[string]any{}
		}
		out["account"] = map[string]any{"id": *x.AccountID, "name": deref(x.AccountName)}
		out["siblings"], out["services"] = siblings, len(siblings)+1
	}
	setup, err := payments.ConfigOf(ctx, s.DB, &isp)
	if err != nil {
		return nil, err
	}
	if setup.Prompt() && setup.Gateway == "mpesa" && setup.Mpesa.Registered && x.Username != "" {
		out["paybill"] = map[string]string{"number": setup.Mpesa.Number, "kind": setup.Mpesa.Kind, "account": x.Username}
	}
	return out, nil
}

func nonEmpty(vs ...string) []string {
	var out []string
	for _, v := range vs {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// $1 isp, $2 kind, $3 state, $4 now, $5 a week from now, $6/$7 today (Nairobi) — the same conditions for the
// counts and the list, so the numbers on the tabs always match what the tab shows.
const subStateSQL = `CASE $3::text
	WHEN 'disabled' THEN s.is_disabled
	WHEN 'never' THEN NOT s.is_disabled AND s.expires_at IS NULL
	WHEN 'expired' THEN NOT s.is_disabled AND s.expires_at <= $4
	WHEN 'expiring' THEN NOT s.is_disabled AND s.kind = 'pppoe' AND s.expires_at > $4 AND s.expires_at <= $5
	WHEN 'active' THEN NOT s.is_disabled AND s.expires_at > $4 AND NOT (s.kind = 'pppoe' AND s.expires_at <= $5)
	WHEN 'today' THEN NOT s.is_disabled AND s.kind = 'pppoe' AND s.expires_at >= $6 AND s.expires_at < $7 END`

const subCounts = `SELECT count(*),
	count(*) FILTER (WHERE NOT s.is_disabled AND s.expires_at > $3 AND NOT (s.kind = 'pppoe' AND s.expires_at <= $4)),
	count(*) FILTER (WHERE NOT s.is_disabled AND s.kind = 'pppoe' AND s.expires_at > $3 AND s.expires_at <= $4),
	count(*) FILTER (WHERE NOT s.is_disabled AND s.expires_at <= $3),
	count(*) FILTER (WHERE NOT s.is_disabled AND s.expires_at IS NULL),
	count(*) FILTER (WHERE s.is_disabled),
	count(*) FILTER (WHERE NOT s.is_disabled AND s.kind = 'pppoe' AND s.expires_at >= $5 AND s.expires_at < $6)
	FROM subscribers_subscriber s WHERE s.isp_id = $1 AND ($2::text IS NULL OR s.kind = $2)`

// $8 search (a LIKE pattern), $9 phone, $10 MAC, $11 router
const subFilter = `WHERE s.isp_id = $1 AND ($2::text IS NULL OR s.kind = $2) AND ($3::text IS NULL OR ` + subStateSQL + `)
	AND ($8::text IS NULL OR s.full_name ILIKE $8 OR s.username ILIKE $8 OR s.phone = $9::text OR s.mac_address = $10::text)
	AND ($11::uuid IS NULL OR s.router_id = $11) `

func today(now time.Time) (time.Time, time.Time) {
	l := now.In(messages.Nairobi)
	start := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, messages.Nairobi)
	return start, start.Add(24 * time.Hour)
}

func (s *Server) listSubscribers(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	q := r.URL.Query()
	var kind, state, like, phone, mac, router any
	if k := q.Get("kind"); k != "" {
		if kindLabels[k] == "" {
			return 0, nil, invalid("kind", "Input should be 'pppoe' or 'hotspot'")
		}
		kind = k
	}
	if v := q.Get("state"); v != "" {
		if !subStates[v] {
			return 0, nil, invalid("state", "String should match pattern '^(active|expiring|expired|never|disabled|today)$'")
		}
		state = v
	}
	if term := q.Get("q"); term != "" {
		if len([]rune(term)) > 64 {
			return 0, nil, invalid("q", "String should have at most 64 characters")
		}
		term = strings.TrimSpace(term)
		like = "%" + likeEscape(term) + "%"
		if p := payments.NormalizePhone(term); p != "" {
			phone = p
		}
		if m := NormalizeMAC(term); m != "" {
			mac = m
		}
	}
	if v := q.Get("router_id"); v != "" {
		if !isUUID(v) {
			return 0, nil, invalid("router_id", "Input should be a valid UUID")
		}
		router = v
	}
	page, err := r.queryInt("page", 1, 1, math.MaxInt32)
	if err != nil {
		return 0, nil, err
	}
	size, err := r.queryInt("page_size", 50, 1, 100)
	if err != nil {
		return 0, nil, err
	}
	now := time.Now()
	soon := now.Add(expiringWithin)
	start, end := today(now)
	var c [7]int
	if err := s.DB.QueryRow(r.Context(), subCounts, t.ISP.ID, kind, now, soon, start, end).
		Scan(&c[0], &c[1], &c[2], &c[3], &c[4], &c[5], &c[6]); err != nil {
		return 0, nil, err
	}
	counts := map[string]int{"total": c[0], "active": c[1], "expiring": c[2], "expired": c[3], "never": c[4], "disabled": c[5], "today": c[6]}
	args := []any{t.ISP.ID, kind, state, now, soon, start, end, like, phone, mac, router}
	total := c[0]
	if state != nil || like != nil || router != nil {
		if err := s.DB.QueryRow(r.Context(), `SELECT count(*) FROM subscribers_subscriber s `+subFilter, args...).Scan(&total); err != nil {
			return 0, nil, err
		}
	}
	rows, err := s.DB.Query(r.Context(), staffSubSelect+subFilter+`ORDER BY s.created_at DESC LIMIT $12 OFFSET $13`,
		append(args, size, (page-1)*size)...)
	if err != nil {
		return 0, nil, err
	}
	list, err := pgx.CollectRows(rows, scanSub)
	if err != nil {
		return 0, nil, err
	}
	items := make([]map[string]any, len(list))
	for i, x := range list {
		items[i] = x.out(now)
	}
	return 200, map[string]any{"items": items, "total": total, "page": page, "page_size": size, "counts": counts}, nil
}

func (s *Server) getSubscriber(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	d, err := s.subDetail(r.Context(), t.ISP.ID, r.PathValue("id"))
	return 200, d, err
}

// ---- checks ----------------------------------------------------------------------------------------------------------

// subFields reads the optional text fields of a create or an edit; present tells which were sent.
type subFields struct {
	vals    map[string]*string
	present map[string]bool
	raw     map[string]json.RawMessage
}

var subTextLimits = map[string]int{"full_name": 120, "phone": 20, "email": 254, "location": 160, "username": 64, "password": 64,
	"mac_address": 20, "notes": 255}

func readSubFields(r *Request) (*subFields, error) {
	f := &subFields{vals: map[string]*string{}, present: map[string]bool{}}
	if err := r.decode(&f.raw); err != nil {
		return nil, err
	}
	for k, limit := range subTextLimits {
		v, ok := f.raw[k]
		if !ok {
			continue
		}
		f.present[k] = true
		if string(v) == "null" {
			f.vals[k] = nil
			continue
		}
		var x string
		if json.Unmarshal(v, &x) != nil {
			return nil, invalid(k, "Input should be a valid string")
		}
		if len([]rune(x)) > limit {
			return nil, invalid(k, fmt.Sprintf("String should have at most %d characters", limit))
		}
		f.vals[k] = &x
	}
	if p := f.vals["phone"]; p != nil && *p != "" {
		n := payments.NormalizePhone(*p)
		if n == "" {
			return nil, invalid("phone", "Enter a Safaricom number, e.g. 0712 345 678.")
		}
		f.vals["phone"] = &n
	}
	if m := f.vals["mac_address"]; m != nil && *m != "" {
		n := NormalizeMAC(*m)
		if n == "" {
			return nil, invalid("mac_address", "Enter the device's MAC address, e.g. AA:BB:CC:DD:EE:FF.")
		}
		f.vals["mac_address"] = &n
	}
	return f, nil
}

func (f *subFields) text(k string) string { return strings.TrimSpace(deref(f.vals[k])) }

// uuidField: an optional id in the body ("" or null for none).
func (f *subFields) uuidField(k string) (*string, error) {
	v, ok := f.raw[k]
	if !ok || string(v) == "null" {
		return nil, nil
	}
	var x string
	if json.Unmarshal(v, &x) != nil || !isUUID(x) {
		return nil, invalid(k, "Input should be a valid UUID")
	}
	x = strings.ToLower(x)
	return &x, nil
}

func (f *subFields) coord(k string, lo, hi float64) (*float64, error) {
	v, ok := f.raw[k]
	if !ok || string(v) == "null" {
		return nil, nil
	}
	var x float64
	if json.Unmarshal(v, &x) != nil {
		return nil, invalid(k, "Input should be a valid number")
	}
	if x < lo || x > hi {
		return nil, invalid(k, fmt.Sprintf("Input should be between %g and %g", lo, hi))
	}
	return &x, nil
}

func badUsername() error {
	return Fail(400, "validation_error", "Names use letters, numbers and . _ @ - with no spaces (3 to 64 characters).").
		With(map[string]any{"field": "username"})
}

// freeUsername: the name if no one at this ISP has it (any case), else the first free john1, john2, ...
func (s *Server) freeUsername(ctx context.Context, q pgx.Tx, isp, name string) (string, error) {
	base := strings.TrimSpace(name)
	if !usernameRe.MatchString(base) {
		return "", badUsername()
	}
	rows, err := q.Query(ctx, `SELECT lower(username) FROM subscribers_subscriber WHERE isp_id = $1 AND upper(username) LIKE $2`,
		isp, strings.ToUpper(likeEscape(base))+"%")
	if err != nil {
		return "", err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for _, n := range names {
		taken[n] = true
	}
	if !taken[strings.ToLower(base)] {
		return base, nil
	}
	n := 1
	for taken[strings.ToLower(base+strconv.Itoa(n))] {
		n++
	}
	suffix := strconv.Itoa(n)
	name = base
	if len(name)+len(suffix) > 64 {
		name = name[:64-len(suffix)]
	}
	if !usernameRe.MatchString(name + suffix) {
		return "", badUsername()
	}
	return name + suffix, nil
}

func (s *Server) usernameFree(ctx context.Context, q pgx.Tx, isp, name, except string) error {
	var taken bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM subscribers_subscriber WHERE upper(username) = upper($2::text) AND isp_id = $1
		AND id <> $3)`, isp, name, except).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return conflict("username_taken", "Another customer already uses this name. Add a number or their surname.").
			With(map[string]any{"field": "username"})
	}
	return nil
}

// subRouter: a hotspot customer's router must be the ISP's and serve hotspot customers.
func (s *Server) subRouter(ctx context.Context, isp string, id *string, kind string) error {
	if id == nil {
		return nil
	}
	var name, mode string
	err := s.DB.QueryRow(ctx, `SELECT name, mode FROM routers_router WHERE isp_id = $1 AND id = $2`, isp, *id).Scan(&name, &mode)
	if errors.Is(err, pgx.ErrNoRows) {
		return Fail(400, "validation_error", "Choose one of your routers.").With(map[string]any{"field": "router_id"})
	}
	if err != nil {
		return err
	}
	if mode != kind && mode != "both" {
		return Fail(400, "validation_error", name+" doesn't serve "+kindLabels[kind]+" customers.").With(map[string]any{"field": "router_id"})
	}
	return nil
}

// subConflict turns a unique index refusing a row into what staff can act on.
func subConflict(err error, kind string) error {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "23505" {
		return err
	}
	switch {
	case strings.Contains(pg.ConstraintName, "username"):
		return conflict("username_taken", "Another customer already uses this username.").With(map[string]any{"field": "username"})
	case kind == "hotspot":
		return conflict("mac_taken", "This device is already registered.").With(map[string]any{"field": "mac_address"})
	}
	return conflict("duplicate", "Duplicate customer.")
}

// subChanged (inside the change's transaction) marks the routers that carry this customer out of date: PPPoE on
// every PPPoE router; hotspot on its router, or every hotspot router when it has none. Plus the one it was on.
func subChanged(ctx context.Context, q pgx.Tx, sub string, previous *string) error {
	_, err := q.Exec(ctx, `UPDATE routers_router r SET packages_changed_at = now() FROM subscribers_subscriber s
		WHERE s.id = $1 AND r.isp_id = s.isp_id AND (
			(s.kind = 'pppoe' AND r.mode IN ('pppoe', 'both'))
			OR (s.kind = 'hotspot' AND (r.id = s.router_id OR (s.router_id IS NULL AND r.mode IN ('hotspot', 'both'))))
			OR r.id = $2::uuid)`, sub, previous)
	return err
}

func randomFrom(alphabet string, n int) (string, error) {
	max := big.NewInt(int64(len(alphabet)))
	b := make([]byte, n)
	for i := range b {
		k, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = alphabet[k.Int64()]
	}
	return string(b), nil
}

// freshLoginCode: a hotspot login code no one at this ISP has (a PPPoE username included, ignoring case).
func freshLoginCode(ctx context.Context, q pgx.Tx, isp string) (string, error) {
	for {
		code := loginCode()
		var taken bool
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM subscribers_subscriber WHERE upper(username) = $2 AND isp_id = $1)`,
			isp, code).Scan(&taken); err != nil || !taken {
			return code, err
		}
	}
}

// ---- writes ----------------------------------------------------------------------------------------------------------

func (s *Server) subAudit(r *Request, q pgx.Tx, action, isp string, x *subRow, payload map[string]any) error {
	return s.auditIn(r, q, action, &isp, "Subscriber", x.ID, x.label(), payload)
}

func (s *Server) createSubscriber(r *Request) (int, any, error) {
	t, err := s.tenant(r, subWriteRoles...)
	if err != nil {
		return 0, nil, err
	}
	f, err := readSubFields(r)
	if err != nil {
		return 0, nil, err
	}
	var kind string
	if v, ok := f.raw["kind"]; !ok || json.Unmarshal(v, &kind) != nil {
		return 0, nil, invalid("kind", "Field required")
	}
	if kindLabels[kind] == "" {
		return 0, nil, invalid("kind", "Input should be 'pppoe' or 'hotspot'")
	}
	lat, err := f.coord("latitude", -5.5, 5.5)
	if err != nil {
		return 0, nil, err
	}
	lng, err := f.coord("longitude", 33.5, 42.5)
	if err != nil {
		return 0, nil, err
	}
	ids := map[string]*string{}
	for _, k := range []string{"router_id", "package_id", "same_customer_as"} {
		if ids[k], err = f.uuidField(k); err != nil {
			return 0, nil, err
		}
	}
	routerID := ids["router_id"]
	if kind == "pppoe" { // PPPoE logins go on every PPPoE router; where they connect is recorded when they're seen online
		routerID = nil
	} else if err := s.subRouter(r.Context(), t.ISP.ID, routerID, kind); err != nil {
		return 0, nil, err
	}
	x := &subRow{Kind: kind, FullName: f.text("full_name"), Phone: deref(f.vals["phone"]), Email: f.text("email"),
		Location: f.text("location"), MAC: deref(f.vals["mac_address"]), Notes: f.text("notes")}
	var located *time.Time
	if lat != nil && lng != nil {
		la, lo := round(*lat, 5), round(*lng, 5)
		now := time.Now()
		x.Lat, x.Lng, located = &la, &lo, &now
		if a, ok := geo.Locate(la, lo); ok {
			x.County, x.Subcounty, x.Ward = a.County, a.Subcounty, a.Ward
		}
	}
	var pkg *payments.Package
	var id string
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		var account *string
		if owner := ids["same_customer_as"]; owner != nil {
			var err error
			if account, err = s.accountFor(r.Context(), q, t.ISP.ID, *owner); err != nil {
				return err
			}
		}
		// The name staff give is their username on the router. Hotspot: the password is the same value, and the
		// device's MAC is filled in by their first sign-in on the Wi-Fi page.
		var err error
		if x.Username, err = s.freeUsername(r.Context(), q, t.ISP.ID, deref(f.vals["username"])); err != nil {
			return err
		}
		password := ""
		if kind == "pppoe" {
			if password = f.text("password"); password == "" {
				if password, err = randomFrom(passwordAlphabet, 10); err != nil {
					return err
				}
			}
			if x.PasswordEnc, err = s.Ring.Encrypt(r.Context(), &t.ISP.ID, password); err != nil {
				return err
			}
		}
		if p := ids["package_id"]; p != nil {
			if pkg, err = s.voucherPackage(r.Context(), t.ISP.ID, p); err != nil {
				return err
			}
			if pkg.Kind != kind { // checked before the customer is made, so nothing is half-done
				return Fail(400, "validation_error", "That's a "+kindLabels[pkg.Kind]+" package; this customer is "+kindLabels[kind]+".").
					With(map[string]any{"field": "package_id"})
			}
		}
		if err := q.QueryRow(r.Context(), `INSERT INTO subscribers_subscriber (id, created_at, updated_at, isp_id, kind, full_name, phone,
				email, location, latitude, longitude, county, subcounty, ward, located_at, router_id, username, password_enc, mac_address,
				notes, is_disabled, account_id, credit)
			VALUES (gen_random_uuid(), now(), now(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, false, $18, 0)
			RETURNING id::text`, t.ISP.ID, kind, x.FullName, x.Phone, x.Email, x.Location, x.Lat, x.Lng, x.County, x.Subcounty, x.Ward,
			located, routerID, x.Username, x.PasswordEnc, x.MAC, x.Notes, account).Scan(&id); err != nil {
			return subConflict(err, kind)
		}
		x.ID = id
		if err := s.subAudit(r, q, "subscriber.created", t.ISP.ID, x, map[string]any{"kind": kind, "login": x.login()}); err != nil {
			return err
		}
		if err := subChanged(r.Context(), q, id, nil); err != nil {
			return err
		}
		if pkg != nil {
			return payments.AssignPackageBy(r.Context(), q, id, pkg, "manual", pkg.Price, nil, &r.User.ID)
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	d, err := s.subDetail(r.Context(), t.ISP.ID, id)
	return 201, d, err
}

// accountFor: the customer group `owner` belongs to, made from their details the first time.
func (s *Server) accountFor(ctx context.Context, q pgx.Tx, isp, owner string) (*string, error) {
	var account *string
	var name, phone, email string
	err := q.QueryRow(ctx, `SELECT account_id::text, full_name, phone, email FROM subscribers_subscriber WHERE isp_id = $1 AND id = $2 FOR UPDATE`,
		isp, owner).Scan(&account, &name, &phone, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("Customer not found.")
	}
	if err != nil || account != nil {
		return account, err
	}
	var id string
	if err := q.QueryRow(ctx, `INSERT INTO subscribers_customeraccount (id, created_at, updated_at, isp_id, name, phone, email)
		VALUES (gen_random_uuid(), now(), now(), $1, $2, $3, $4) RETURNING id::text`, isp, name, phone, email).Scan(&id); err != nil {
		return nil, err
	}
	_, err = q.Exec(ctx, `UPDATE subscribers_subscriber SET account_id = $2 WHERE id = $1`, owner, id)
	return &id, err
}

// Take a service out of the customer's group (it was linked to the wrong person). A group of one is no group.
func (s *Server) separateSubscriber(r *Request) (int, any, error) {
	t, err := s.tenant(r, subWriteRoles...)
	if err != nil {
		return 0, nil, err
	}
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		x, err := s.subOf(r.Context(), q, t.ISP.ID, r.PathValue("id"), true)
		if err != nil || x.AccountID == nil {
			return err
		}
		if _, err := q.Exec(r.Context(), `UPDATE subscribers_subscriber SET account_id = NULL WHERE id = $1`, x.ID); err != nil {
			return err
		}
		_, err = q.Exec(r.Context(), `WITH left_ AS (SELECT count(*) AS n FROM subscribers_subscriber WHERE account_id = $1)
			DELETE FROM subscribers_customeraccount a USING left_ WHERE a.id = $1 AND left_.n <= 1`, *x.AccountID)
		return err // the last one left is unlinked by the delete (ON DELETE SET NULL)
	})
	if err != nil {
		return 0, nil, err
	}
	d, err := s.subDetail(r.Context(), t.ISP.ID, r.PathValue("id"))
	return 200, d, err
}

func (s *Server) updateSubscriber(r *Request) (int, any, error) {
	t, err := s.tenant(r, subWriteRoles...)
	if err != nil {
		return 0, nil, err
	}
	f, err := readSubFields(r)
	if err != nil {
		return 0, nil, err
	}
	_, routerSent := f.raw["router_id"]
	routerID, err := f.uuidField("router_id")
	if err != nil {
		return 0, nil, err
	}
	x, err := s.subOf(r.Context(), nil, t.ISP.ID, r.PathValue("id"), false)
	if err != nil {
		return 0, nil, err
	}
	previous := x.RouterID
	if routerSent && x.Kind == "hotspot" { // PPPoE: set by where they're seen online, not by staff
		if err := s.subRouter(r.Context(), t.ISP.ID, routerID, x.Kind); err != nil {
			return 0, nil, err
		}
		x.RouterID = routerID
	}
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		if f.present["username"] {
			name := f.text("username")
			if !usernameRe.MatchString(name) {
				return badUsername()
			}
			if err := s.usernameFree(r.Context(), q, t.ISP.ID, name, x.ID); err != nil {
				return err
			}
			x.Username = name
		}
		for k, dst := range map[string]*string{"full_name": &x.FullName, "phone": &x.Phone, "email": &x.Email, "location": &x.Location,
			"mac_address": &x.MAC, "notes": &x.Notes} {
			if f.present[k] {
				*dst = f.text(k)
			}
		}
		if _, err := q.Exec(r.Context(), `UPDATE subscribers_subscriber SET full_name = $2, phone = $3, email = $4, location = $5,
				mac_address = $6, notes = $7, username = $8, router_id = $9, updated_at = now() WHERE id = $1`,
			x.ID, x.FullName, x.Phone, x.Email, x.Location, x.MAC, x.Notes, x.Username, x.RouterID); err != nil {
			return subConflict(err, x.Kind)
		}
		if err := s.subAudit(r, q, "subscriber.updated", t.ISP.ID, x, map[string]any{"kind": x.Kind, "login": x.login()}); err != nil {
			return err
		}
		return subChanged(r.Context(), q, x.ID, previous)
	})
	if err != nil {
		return 0, nil, err
	}
	d, err := s.subDetail(r.Context(), t.ISP.ID, x.ID)
	return 200, d, err
}

// Pin where the customer is: at sign-up, or later on site (the installer's phone). The router isn't touched.
func (s *Server) locateSubscriber(r *Request) (int, any, error) {
	t, err := s.tenant(r, subLocateRoles...)
	if err != nil {
		return 0, nil, err
	}
	f, err := readSubFields(r)
	if err != nil {
		return 0, nil, err
	}
	lat, err := f.coord("latitude", -5.5, 5.5)
	if err != nil {
		return 0, nil, err
	}
	lng, err := f.coord("longitude", 33.5, 42.5)
	if err != nil {
		return 0, nil, err
	}
	x, err := s.subOf(r.Context(), nil, t.ISP.ID, r.PathValue("id"), false)
	if err != nil {
		return 0, nil, err
	}
	if (lat == nil) != (lng == nil) {
		return 0, nil, Fail(400, "validation_error", "Send both latitude and longitude.")
	}
	moved := x.Lat != nil && *x.Lat != 0
	var located *time.Time
	x.County, x.Subcounty, x.Ward = "", "", ""
	if lat != nil {
		la, lo := round(*lat, 5), round(*lng, 5)
		now := time.Now()
		x.Lat, x.Lng, located = &la, &lo, &now
		if a, ok := geo.Locate(la, lo); ok {
			x.County, x.Subcounty, x.Ward = a.County, a.Subcounty, a.Ward
		}
	} else {
		x.Lat, x.Lng = nil, nil
	}
	if f.present["location"] && f.vals["location"] != nil {
		x.Location = f.text("location")
	}
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		if _, err := q.Exec(r.Context(), `UPDATE subscribers_subscriber SET latitude = $2, longitude = $3, located_at = $4, county = $5,
				subcounty = $6, ward = $7, location = $8 WHERE id = $1`, x.ID, x.Lat, x.Lng, located, x.County, x.Subcounty, x.Ward,
			x.Location); err != nil {
			return err
		}
		return s.subAudit(r, q, "subscriber.located", t.ISP.ID, x, map[string]any{"moved": moved, "place": x.Location, "ward": x.Ward,
			"county": x.County})
	})
	if err != nil {
		return 0, nil, err
	}
	Forget("near") // the ISP's map shows pinned customers
	d, err := s.subDetail(r.Context(), t.ISP.ID, x.ID)
	return 200, d, err
}

func parseWhen(field string, v json.RawMessage) (time.Time, error) {
	var raw string
	if json.Unmarshal(v, &raw) != nil {
		return time.Time{}, invalid(field, "Input should be a valid datetime")
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		if t, err = time.ParseInLocation("2006-01-02T15:04:05", raw, time.UTC); err != nil {
			return time.Time{}, invalid(field, "Input should be a valid datetime")
		}
	}
	return t, nil
}

// Set exactly when the service ends. Owner and admins only: it can give free time. A time in the past ends it now
// (syld's expiry loop takes it within seconds).
func (s *Server) setSubscriberExpiry(r *Request) (int, any, error) {
	t, err := s.tenant(r, "owner", "admin")
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Expires *json.RawMessage `json:"expires_at"`
		Reason  *string          `json:"reason"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if in.Expires == nil {
		return 0, nil, invalid("expires_at", "Field required")
	}
	when, err := parseWhen("expires_at", *in.Expires)
	if err != nil {
		return 0, nil, err
	}
	if err := checkText("reason", in.Reason, false, 0, 200); err != nil {
		return 0, nil, err
	}
	id := r.PathValue("id")
	if _, err := s.subOf(r.Context(), nil, t.ISP.ID, id, false); err != nil {
		return 0, nil, err
	}
	if when.After(time.Now().Add(maxExpiryAhead)) {
		return 0, nil, Fail(400, "validation_error", "Pick a date within the next two years.").With(map[string]any{"field": "expires_at"})
	}
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		x, err := s.subOf(r.Context(), q, t.ISP.ID, id, true)
		if err != nil {
			return err
		}
		if x.PkgID == nil {
			return Fail(400, "no_package", "Give this customer a package first; then you can change when it ends.")
		}
		if _, err := q.Exec(r.Context(), `UPDATE subscribers_subscriber SET expires_at = $2, expired_handled_at = NULL, updated_at = now()
			WHERE id = $1`, x.ID, when); err != nil {
			return err
		}
		if _, err := q.Exec(r.Context(), `UPDATE subscribers_subscription SET expires_at = $2 WHERE id = (SELECT id FROM subscribers_subscription
			WHERE subscriber_id = $1 ORDER BY starts_at DESC, created_at DESC LIMIT 1)`, x.ID, when); err != nil {
			return err
		}
		var from any
		if x.Expires != nil {
			from = payments.PyTime(*x.Expires)
		}
		if err := s.subAudit(r, q, "subscriber.expiry_changed", t.ISP.ID, x, map[string]any{"from": from, "to": payments.PyTime(when),
			"reason": messages.Cut(strings.TrimSpace(deref(in.Reason)), 200)}); err != nil {
			return err
		}
		return subChanged(r.Context(), q, x.ID, nil)
	})
	if err != nil {
		return 0, nil, err
	}
	d, err := s.subDetail(r.Context(), t.ISP.ID, id)
	return 200, d, err
}

// Give or renew a package (paid in cash, say). Renewing early adds the time after the current period.
func (s *Server) assignSubscriberPackage(r *Request) (int, any, error) {
	t, err := s.tenant(r, subWriteRoles...)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		PackageID *string          `json:"package_id"`
		Price     *json.RawMessage `json:"price"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if in.PackageID == nil {
		return 0, nil, invalid("package_id", "Field required")
	}
	if !isUUID(*in.PackageID) {
		return 0, nil, invalid("package_id", "Input should be a valid UUID")
	}
	var price *int64
	if in.Price != nil && string(*in.Price) != "null" {
		c, err := billing.Cents(strings.Trim(strings.TrimSpace(string(*in.Price)), `"`))
		if err != nil {
			return 0, nil, invalid("price", "Input should be a valid decimal")
		}
		if c < 0 || c > 1_000_000*100 {
			return 0, nil, invalid("price", "Input should be between 0 and 1000000")
		}
		price = &c
	}
	x, err := s.subOf(r.Context(), nil, t.ISP.ID, r.PathValue("id"), false)
	if err != nil {
		return 0, nil, err
	}
	pkg, err := s.voucherPackage(r.Context(), t.ISP.ID, in.PackageID)
	if err != nil {
		return 0, nil, err
	}
	if pkg.Kind != x.Kind {
		return 0, nil, Fail(400, "validation_error", "That's a "+kindLabels[pkg.Kind]+" package; this customer is "+kindLabels[x.Kind]+".").
			With(map[string]any{"field": "package_id"})
	}
	amount := pkg.Price
	if price != nil {
		amount = *price
	}
	if err := pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		return payments.AssignPackageBy(r.Context(), q, x.ID, pkg, "manual", amount, nil, &r.User.ID)
	}); err != nil {
		return 0, nil, err
	}
	d, err := s.subDetail(r.Context(), t.ISP.ID, x.ID)
	return 200, d, err
}

func (s *Server) setSubscriberDisabled(r *Request) (int, any, error) {
	t, err := s.tenant(r, subWriteRoles...)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Disabled *bool `json:"disabled"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if in.Disabled == nil {
		return 0, nil, invalid("disabled", "Field required")
	}
	x, err := s.subOf(r.Context(), nil, t.ISP.ID, r.PathValue("id"), false)
	if err != nil {
		return 0, nil, err
	}
	action := "subscriber.enabled"
	if *in.Disabled {
		action = "subscriber.disabled"
	}
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		if _, err := q.Exec(r.Context(), `UPDATE subscribers_subscriber SET is_disabled = $2, updated_at = now() WHERE id = $1`, x.ID, *in.Disabled); err != nil {
			return err
		}
		if err := s.subAudit(r, q, action, t.ISP.ID, x, map[string]any{"login": x.login()}); err != nil {
			return err
		}
		return subChanged(r.Context(), q, x.ID, nil)
	})
	if err != nil {
		return 0, nil, err
	}
	d, err := s.subDetail(r.Context(), t.ISP.ID, x.ID)
	return 200, d, err
}

// Show (or reset) a PPPoE password so staff can give it to the customer. Every view is audited.
func (s *Server) subscriberPassword(r *Request) (int, any, error) {
	t, err := s.tenant(r, subWriteRoles...)
	if err != nil {
		return 0, nil, err
	}
	reset := false
	if raw := r.URL.Query().Get("reset"); raw != "" {
		b, ok := pyBool(raw)
		if !ok {
			return 0, nil, invalid("reset", "Input should be a valid boolean, unable to interpret input")
		}
		reset = b
	}
	if err := r.limit("pppoe-pw", r.User.ID, 30, 10*time.Minute); err != nil {
		return 0, nil, err
	}
	x, err := s.subOf(r.Context(), nil, t.ISP.ID, r.PathValue("id"), false)
	if err != nil {
		return 0, nil, err
	}
	if x.Kind != "pppoe" {
		return 0, nil, Fail(400, "not_pppoe", "Hotspot customers sign in with their username, which is also the password.")
	}
	password := ""
	if reset {
		if password, err = randomFrom(passwordAlphabet, 10); err != nil {
			return 0, nil, err
		}
		enc, err := s.Ring.Encrypt(r.Context(), &t.ISP.ID, password)
		if err != nil {
			return 0, nil, err
		}
		err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
			if _, err := q.Exec(r.Context(), `UPDATE subscribers_subscriber SET password_enc = $2, updated_at = now() WHERE id = $1`, x.ID, enc); err != nil {
				return err
			}
			if err := s.subAudit(r, q, "subscriber.updated", t.ISP.ID, x, map[string]any{"kind": x.Kind, "login": x.login()}); err != nil {
				return err
			}
			if err := s.subAudit(r, q, "subscriber.password_reset", t.ISP.ID, x, map[string]any{"username": x.Username}); err != nil {
				return err
			}
			return subChanged(r.Context(), q, x.ID, nil)
		})
		if err != nil {
			return 0, nil, err
		}
	} else {
		if x.PasswordEnc != "" {
			if password, err = s.Ring.Decrypt(r.Context(), x.PasswordEnc); err != nil {
				return 0, nil, err
			}
		}
		if err := s.auditTarget(r, "subscriber.password_viewed", &t.ISP.ID, "Subscriber", x.ID, x.label(),
			map[string]any{"username": x.Username}); err != nil {
			return 0, nil, err
		}
	}
	return 200, map[string]any{"username": x.Username, "password": password}, nil
}

// A hotspot customer gets a fresh login code (the old one got shared). Devices signed in with the old code drop off
// at the next sync.
func (s *Server) newSubscriberCode(r *Request) (int, any, error) {
	t, err := s.tenant(r, subWriteRoles...)
	if err != nil {
		return 0, nil, err
	}
	x, err := s.subOf(r.Context(), nil, t.ISP.ID, r.PathValue("id"), false)
	if err != nil {
		return 0, nil, err
	}
	if x.Kind != "hotspot" {
		return 0, nil, Fail(400, "not_hotspot", "Only hotspot customers have a login code.")
	}
	old := x.Username
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		var err error
		if x.Username, err = freshLoginCode(r.Context(), q, t.ISP.ID); err != nil {
			return err
		}
		if _, err := q.Exec(r.Context(), `UPDATE subscribers_subscriber SET username = $2, updated_at = now() WHERE id = $1`, x.ID, x.Username); err != nil {
			return subConflict(err, x.Kind)
		}
		if err := s.subAudit(r, q, "subscriber.updated", t.ISP.ID, x, map[string]any{"kind": x.Kind, "login": x.login()}); err != nil {
			return err
		}
		if err := s.subAudit(r, q, "subscriber.login_code_changed", t.ISP.ID, x, map[string]any{"old": old, "new": x.Username}); err != nil {
			return err
		}
		return subChanged(r.Context(), q, x.ID, nil)
	})
	if err != nil {
		return 0, nil, err
	}
	d, err := s.subDetail(r.Context(), t.ISP.ID, x.ID)
	return 200, d, err
}

// Deleting a customer: Postgres takes their history with them and unlinks tickets and used vouchers (the foreign
// keys' ON DELETE rules); their routers are marked first, while the row still says which they are.
func (s *Server) deleteSubscriber(r *Request) (int, any, error) {
	t, err := s.tenant(r, "owner", "admin")
	if err != nil {
		return 0, nil, err
	}
	x, err := s.subOf(r.Context(), nil, t.ISP.ID, r.PathValue("id"), false)
	if err != nil {
		return 0, nil, err
	}
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		if err := s.subAudit(r, q, "subscriber.deleted", t.ISP.ID, x, map[string]any{"kind": x.Kind, "login": x.login()}); err != nil {
			return err
		}
		if err := subChanged(r.Context(), q, x.ID, nil); err != nil {
			return err
		}
		_, err := q.Exec(r.Context(), `DELETE FROM subscribers_subscriber WHERE id = $1`, x.ID)
		return err
	})
	return 204, nil, err
}

// Send the customer an M-Pesa prompt for a package; when they pay, it's activated.
func (s *Server) subscriberPay(r *Request) (int, any, error) {
	t, err := s.tenant(r, subWriteRoles...)
	if err != nil {
		return 0, nil, err
	}
	f, err := readSubFields(r)
	if err != nil {
		return 0, nil, err
	}
	pkgID, err := f.uuidField("package_id")
	if err != nil {
		return 0, nil, err
	}
	if pkgID == nil {
		return 0, nil, invalid("package_id", "Field required")
	}
	if err := r.limit("sub-pay", r.User.ID, 30, 10*time.Minute); err != nil {
		return 0, nil, err
	}
	x, err := s.subOf(r.Context(), nil, t.ISP.ID, r.PathValue("id"), false)
	if err != nil {
		return 0, nil, err
	}
	pkg, err := s.voucherPackage(r.Context(), t.ISP.ID, pkgID)
	if err != nil || pkg.Kind != x.Kind {
		var e *Error
		if err == nil || errors.As(err, &e) {
			return 0, nil, Fail(400, "validation_error", "Choose one of this customer's packages.").With(map[string]any{"field": "package_id"})
		}
		return 0, nil, err
	}
	phone := deref(f.vals["phone"])
	if phone == "" {
		phone = x.Phone
	}
	if phone == "" {
		return 0, nil, Fail(400, "validation_error", "Add the customer's phone number first.").With(map[string]any{"field": "phone"})
	}
	ref := x.Username
	if ref == "" {
		ref = strings.ReplaceAll(x.MAC, ":", "")
	}
	tx, err := payments.RequestBy(r.Context(), s.DB, s.Cfg.Debug, t.ISP.ID, "subscriber", phone, pkg.Price, cut(ref, 12),
		map[string]any{"subscriber_id": x.ID, "package_id": pkg.ID}, &r.User.ID)
	if err != nil {
		return 0, nil, paymentError(err)
	}
	return 202, map[string]any{"id": tx.ID, "status": "queued", "amount": tx.Amount, "charged_amount": tx.Charged, "test_mode": tx.TestMode}, nil
}
