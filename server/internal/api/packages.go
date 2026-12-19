package api

// Packages and speeds (apps/packages/api.py): what an ISP sells, the speed profiles packages share, and where each
// router stands with them. A change marks the ISP's routers out of date; syld's sync loop sends the profiles.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"syltech/internal/billing"
	"syltech/internal/routers"
)

var (
	writeRoles = []string{"owner", "admin"}
	plainName  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.,+()&@:/-]*$`) // shows in WinBox as a profile name
	poolName   = regexp.MustCompile(`^[A-Za-z0-9_.-]*$`)
	kindLabels = map[string]string{"hotspot": "Hotspot", "pppoe": "PPPoE"}
	units      = map[string]bool{"minutes": true, "hours": true, "days": true, "months": true}
)

const (
	maxKbps     = 10_000_000 // 10 Gb/s
	maxPackages = 500        // an ISP sells tens of packages; a safety cap, not paging
)

func conflict(code, message string) *Error { return Fail(409, code, message) }

func notFound(message string) *Error { return Fail(404, "not_found", message) }

func nameTaken(what string) error {
	return conflict("name_taken", "You already have a "+what+" with this name.").With(map[string]any{"field": "name"})
}

func uniqueOn(err error, constraint string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == constraint
}

// ---- speeds ------------------------------------------------------------------------------------------------------

type bandwidth struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Down      int    `json:"download_kbps"`
	Up        int    `json:"upload_kbps"`
	BurstDown *int   `json:"burst_download_kbps"`
	BurstUp   *int   `json:"burst_upload_kbps"`
	BurstSecs *int   `json:"burst_seconds"`
	Rate      string `json:"rate_limit"`
	Packages  int    `json:"packages"`
}

const bandwidthCols = `b.id::text, b.name, b.download_kbps, b.upload_kbps, b.burst_download_kbps, b.burst_upload_kbps, b.burst_seconds`

func scanBandwidth(row pgx.Row, extra ...any) (*bandwidth, error) {
	b := &bandwidth{}
	err := row.Scan(append([]any{&b.ID, &b.Name, &b.Down, &b.Up, &b.BurstDown, &b.BurstUp, &b.BurstSecs}, extra...)...)
	b.Rate = routers.RateLimit(b.Down, b.Up, b.BurstDown, b.BurstUp, b.BurstSecs)
	return b, err
}

type bandwidthIn struct {
	Name      *string `json:"name"`
	Down      *int    `json:"download_kbps"`
	Up        *int    `json:"upload_kbps"`
	BurstDown *int    `json:"burst_download_kbps"`
	BurstUp   *int    `json:"burst_upload_kbps"`
	BurstSecs *int    `json:"burst_seconds"`
}

func checkName(field string, v *string, lo, hi int) error {
	switch n := len([]rune(deref(v))); {
	case v == nil:
		return invalid(field, "Field required")
	case n < lo:
		return invalid(field, fmt.Sprintf("String should have at least %d characters", lo))
	case n > hi:
		return invalid(field, fmt.Sprintf("String should have at most %d characters", hi))
	case !plainName.MatchString(*v):
		return invalid(field, "String should match pattern '"+plainName.String()+"'")
	}
	return nil
}

func checkRange(field string, v *int, required bool, lo, hi int) error {
	switch {
	case v == nil && required:
		return invalid(field, "Field required")
	case v == nil:
		return nil
	case *v < lo:
		return invalid(field, fmt.Sprintf("Input should be greater than or equal to %d", lo))
	case *v > hi:
		return invalid(field, fmt.Sprintf("Input should be less than or equal to %d", hi))
	}
	return nil
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func (b *bandwidthIn) check() error {
	for _, err := range []error{checkName("name", b.Name, 2, 60), checkRange("download_kbps", b.Down, true, 8, maxKbps),
		checkRange("upload_kbps", b.Up, true, 8, maxKbps), checkRange("burst_download_kbps", b.BurstDown, false, 8, maxKbps),
		checkRange("burst_upload_kbps", b.BurstUp, false, 8, maxKbps), checkRange("burst_seconds", b.BurstSecs, false, 1, 3600)} {
		if err != nil {
			return err
		}
	}
	set := 0
	for _, p := range []*int{b.BurstDown, b.BurstUp, b.BurstSecs} {
		if p != nil {
			set++
		}
	}
	if set > 0 && set < 3 {
		return invalid("non_field", "Burst needs a download speed, an upload speed and a time.")
	}
	if set == 3 && (*b.BurstDown <= *b.Down || *b.BurstUp <= *b.Up) {
		return invalid("non_field", "Burst speeds must be faster than the normal speeds.")
	}
	return nil
}

func (s *Server) bandwidthOf(ctx context.Context, isp, id string) (*bandwidth, error) {
	if !isUUID(id) {
		return nil, invalid("path.bandwidth_id", "Input should be a valid UUID")
	}
	b, err := scanBandwidth(s.DB.QueryRow(ctx, `SELECT `+bandwidthCols+`, (SELECT count(*) FROM packages_package p WHERE p.bandwidth_id = b.id)
		FROM packages_bandwidth b WHERE b.isp_id = $1 AND b.id = $2`, isp, id), new(int))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("Bandwidth profile not found.")
	}
	return b, err
}

func (s *Server) packageRoutes() {
	s.handle("GET /bandwidths", ispAuth, s.listBandwidths)
	s.handle("POST /bandwidths", ispAuth, s.saveBandwidth)
	s.handle("PUT /bandwidths/{id}", ispAuth, s.saveBandwidth)
	s.handle("DELETE /bandwidths/{id}", ispAuth, s.deleteBandwidth)
	s.handle("GET /packages", ispAuth, s.listPackages)
	s.handle("POST /packages", ispAuth, s.savePackage)
	s.handle("GET /packages/{id}", ispAuth, s.getPackage)
	s.handle("PUT /packages/{id}", ispAuth, s.savePackage)
	s.handle("PATCH /packages/{id}", ispAuth, s.setPackageActive)
	s.handle("DELETE /packages/{id}", ispAuth, s.deletePackage)
	s.handle("GET /package-sync", ispAuth, s.syncStatus)
	s.handle("POST /package-sync/{id}", ispAuth, s.syncNow)
}

func (s *Server) listBandwidths(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(r.Context(), `SELECT `+bandwidthCols+`, (SELECT count(*) FROM packages_package p WHERE p.bandwidth_id = b.id)
		FROM packages_bandwidth b WHERE b.isp_id = $1 ORDER BY b.download_kbps, b.name LIMIT 500`, t.ISP.ID)
	if err != nil {
		return 0, nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*bandwidth, error) {
		var n int
		b, err := scanBandwidth(row, &n)
		b.Packages = n
		return b, err
	})
	if out == nil {
		out = []*bandwidth{}
	}
	return 200, out, err
}

func (s *Server) saveBandwidth(r *Request) (int, any, error) {
	t, err := s.tenant(r, writeRoles...)
	if err != nil {
		return 0, nil, err
	}
	var in bandwidthIn
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if err := in.check(); err != nil {
		return 0, nil, err
	}
	id, creating := r.PathValue("id"), r.Method == "POST"
	if !creating {
		if _, err := s.bandwidthOf(r.Context(), t.ISP.ID, id); err != nil {
			return 0, nil, err
		}
	}
	rate := routers.RateLimit(*in.Down, *in.Up, in.BurstDown, in.BurstUp, in.BurstSecs)
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		action := "bandwidth.updated"
		if creating {
			action = "bandwidth.created"
			if err := q.QueryRow(r.Context(), `INSERT INTO packages_bandwidth (id, created_at, updated_at, name, download_kbps, upload_kbps,
					burst_download_kbps, burst_upload_kbps, burst_seconds, isp_id)
				VALUES (gen_random_uuid(), now(), now(), $1, $2, $3, $4, $5, $6, $7) RETURNING id::text`,
				*in.Name, *in.Down, *in.Up, in.BurstDown, in.BurstUp, in.BurstSecs, t.ISP.ID).Scan(&id); err != nil {
				return err
			}
		} else if _, err := q.Exec(r.Context(), `UPDATE packages_bandwidth SET name = $3, download_kbps = $4, upload_kbps = $5,
				burst_download_kbps = $6, burst_upload_kbps = $7, burst_seconds = $8, updated_at = now() WHERE isp_id = $1 AND id = $2`,
			t.ISP.ID, id, *in.Name, *in.Down, *in.Up, in.BurstDown, in.BurstUp, in.BurstSecs); err != nil {
			return err
		}
		if err := s.auditIn(r, q, action, &t.ISP.ID, "Bandwidth", id, *in.Name, map[string]any{"name": *in.Name, "rate": rate}); err != nil {
			return err
		}
		if creating {
			return nil
		}
		var used bool
		if err := q.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM packages_package WHERE bandwidth_id = $1)`, id).Scan(&used); err != nil || !used {
			return err
		}
		return s.packagesChanged(r.Context(), q, t.ISP) // the new speed must reach the routers
	})
	if uniqueOn(err, "bandwidth_unique_name_per_isp") {
		return 0, nil, nameTaken("bandwidth profile")
	}
	if err != nil {
		return 0, nil, err
	}
	s.afterPackagesChanged(t.ISP)
	b, err := s.bandwidthOf(r.Context(), t.ISP.ID, id)
	if err != nil {
		return 0, nil, err
	}
	if creating {
		b.Packages = 0
		return 201, b, nil
	}
	return 200, b, s.DB.QueryRow(r.Context(), `SELECT count(*) FROM packages_package WHERE bandwidth_id = $1`, id).Scan(&b.Packages)
}

func (s *Server) deleteBandwidth(r *Request) (int, any, error) {
	t, err := s.tenant(r, writeRoles...)
	if err != nil {
		return 0, nil, err
	}
	b, err := s.bandwidthOf(r.Context(), t.ISP.ID, r.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	var n int
	if err := s.DB.QueryRow(r.Context(), `SELECT count(*) FROM packages_package WHERE bandwidth_id = $1`, b.ID).Scan(&n); err != nil {
		return 0, nil, err
	}
	if n > 0 {
		s1, s2 := "s", ""
		if n == 1 {
			s1, s2 = "", "s"
		}
		return 0, nil, conflict("bandwidth_in_use", fmt.Sprintf("%d package%s use%s this speed. Move them to another speed first.", n, s1, s2))
	}
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		if err := s.auditIn(r, q, "bandwidth.deleted", &t.ISP.ID, "Bandwidth", b.ID, b.Name, map[string]any{"name": b.Name}); err != nil {
			return err
		}
		_, err := q.Exec(r.Context(), `DELETE FROM packages_bandwidth WHERE id = $1 AND NOT EXISTS (SELECT 1 FROM packages_package WHERE bandwidth_id = $1)`, b.ID)
		return err
	})
	return 204, nil, err
}

// ---- packages ------------------------------------------------------------------------------------------------------

type packageOut struct {
	ID          string     `json:"id"`
	Kind        string     `json:"kind"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Bandwidth   *bandwidth `json:"bandwidth"`
	Price       string     `json:"price"`
	Currency    string     `json:"currency"`
	Value       int        `json:"validity_value"`
	Unit        string     `json:"validity_unit"`
	Shared      int        `json:"shared_users"`
	DataMB      *int       `json:"data_limit_mb"`
	Pool        string     `json:"address_pool"`
	Active      bool       `json:"is_active"`
	AllRouters  bool       `json:"all_routers"`
	Broadcasts  bool       `json:"allow_broadcasts"`
	RouterIDs   []string   `json:"router_ids"`
	Created     Time       `json:"created_at"`
}

// The routers a package is offered on, in the routers' order (by name), as Django's prefetch read them.
const packageSelect = `SELECT p.id::text, p.kind, p.name, p.description, p.price::text, p.validity_value, p.validity_unit, p.shared_users,
		p.data_limit_mb, p.address_pool, p.is_active, p.all_routers, p.allow_broadcasts, p.created_at,
		COALESCE((SELECT array_agg(r.id::text ORDER BY r.name) FROM packages_package_routers pr JOIN routers_router r ON r.id = pr.router_id
			WHERE pr.package_id = p.id), '{}'), ` + bandwidthCols + `
	FROM packages_package p JOIN packages_bandwidth b ON b.id = p.bandwidth_id `

// packageWhere is SQL written in this file (a typed constant), never text from a request.
type packageWhere string

const (
	packageByID   packageWhere = `WHERE p.isp_id = $1 AND p.id = $2`
	packageFilter packageWhere = `WHERE p.isp_id = $1 AND ($2::text IS NULL OR p.kind = $2) AND ($3::boolean IS NULL OR p.is_active = $3)
		AND ($4::text IS NULL OR p.name ILIKE $4) ORDER BY p.kind, p.price, p.name LIMIT 500`
)

func (s *Server) packages(ctx context.Context, where packageWhere, args ...any) ([]*packageOut, error) {
	rows, err := s.DB.Query(ctx, packageSelect+string(where), args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*packageOut, error) {
		p := &packageOut{Currency: "KES"}
		var created time.Time
		b := &bandwidth{}
		err := row.Scan(&p.ID, &p.Kind, &p.Name, &p.Description, &p.Price, &p.Value, &p.Unit, &p.Shared, &p.DataMB, &p.Pool, &p.Active,
			&p.AllRouters, &p.Broadcasts, &created, &p.RouterIDs, &b.ID, &b.Name, &b.Down, &b.Up, &b.BurstDown, &b.BurstUp, &b.BurstSecs)
		b.Rate = routers.RateLimit(b.Down, b.Up, b.BurstDown, b.BurstUp, b.BurstSecs)
		p.Bandwidth, p.Created = b, Time(created)
		return p, err
	})
	if out == nil {
		out = []*packageOut{}
	}
	return out, err
}

func (s *Server) packageOf(ctx context.Context, isp, id string) (*packageOut, error) {
	if !isUUID(id) {
		return nil, invalid("path.package_id", "Input should be a valid UUID")
	}
	list, err := s.packages(ctx, packageByID, isp, id)
	if err == nil && len(list) == 0 {
		return nil, notFound("Package not found.")
	}
	if err != nil {
		return nil, err
	}
	return list[0], nil
}

func (s *Server) listPackages(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	q := r.URL.Query()
	var kind, like any
	var active any
	if k := q.Get("kind"); k != "" {
		if kindLabels[k] == "" {
			return 0, nil, invalid("kind", "Input should be 'hotspot' or 'pppoe'")
		}
		kind = k
	}
	if raw := q.Get("active"); raw != "" {
		b, ok := pyBool(raw)
		if !ok {
			return 0, nil, invalid("active", "Input should be a valid boolean, unable to interpret input")
		}
		active = b
	}
	if term := q.Get("q"); term != "" {
		if len([]rune(term)) > 60 {
			return 0, nil, invalid("q", "String should have at most 60 characters")
		}
		like = "%" + likeEscape(term) + "%"
	}
	counts := map[string]int{}
	var total, hotspot, pppoe, inactive int
	if err := s.DB.QueryRow(r.Context(), `SELECT count(*), count(*) FILTER (WHERE kind = 'hotspot'), count(*) FILTER (WHERE kind = 'pppoe'),
		count(*) FILTER (WHERE NOT is_active) FROM packages_package WHERE isp_id = $1`, t.ISP.ID).Scan(&total, &hotspot, &pppoe, &inactive); err != nil {
		return 0, nil, err
	}
	counts["total"], counts["hotspot"], counts["pppoe"], counts["inactive"] = total, hotspot, pppoe, inactive
	items, err := s.packages(r.Context(), packageFilter, t.ISP.ID, kind, active, like)
	return 200, map[string]any{"items": items, "counts": counts}, err
}

// pyBool reads a query flag the way Pydantic does.
func pyBool(raw string) (bool, bool) {
	switch strings.ToLower(raw) {
	case "1", "true", "t", "yes", "y", "on":
		return true, true
	case "0", "false", "f", "no", "n", "off":
		return false, true
	}
	return false, false
}

func (s *Server) getPackage(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	p, err := s.packageOf(r.Context(), t.ISP.ID, r.PathValue("id"))
	return 200, p, err
}

type packageIn struct {
	Kind        *string          `json:"kind"`
	Name        *string          `json:"name"`
	Description *string          `json:"description"`
	BandwidthID *string          `json:"bandwidth_id"`
	Price       *json.RawMessage `json:"price"`
	Value       *int             `json:"validity_value"`
	Unit        *string          `json:"validity_unit"`
	Shared      *int             `json:"shared_users"`
	DataMB      *int             `json:"data_limit_mb"`
	Pool        *string          `json:"address_pool"`
	Active      *bool            `json:"is_active"`
	AllRouters  *bool            `json:"all_routers"`
	Broadcasts  *bool            `json:"allow_broadcasts"`
	RouterIDs   *[]string        `json:"router_ids"`

	price     int64
	priceText string // as given, for the audit record (Django kept the Decimal it was sent)
}

func (p *packageIn) check() error {
	if p.Kind == nil {
		return invalid("kind", "Field required")
	}
	if kindLabels[*p.Kind] == "" {
		return invalid("kind", "Input should be 'hotspot' or 'pppoe'")
	}
	if err := checkName("name", p.Name, 2, 60); err != nil {
		return err
	}
	if p.Description != nil && len([]rune(*p.Description)) > 160 {
		return invalid("description", "String should have at most 160 characters")
	}
	if p.BandwidthID == nil {
		return invalid("bandwidth_id", "Field required")
	}
	if !isUUID(*p.BandwidthID) {
		return invalid("bandwidth_id", "Input should be a valid UUID")
	}
	if p.Price == nil {
		return invalid("price", "Field required")
	}
	raw := strings.TrimSpace(string(*p.Price))
	if strings.HasPrefix(raw, `"`) {
		_ = json.Unmarshal(*p.Price, &raw)
		raw = strings.TrimSpace(raw)
	}
	if _, err := strconv.ParseFloat(raw, 64); err != nil || strings.ContainsAny(raw, "eE") {
		return invalid("price", "Input should be a valid decimal")
	}
	c, err := billing.Cents(raw)
	if err != nil {
		return invalid("price", "Decimal input should have no more than 2 decimal places")
	}
	if c < 0 {
		return invalid("price", "Input should be greater than or equal to 0")
	}
	if c > 1_000_000*100 {
		return invalid("price", "Input should be less than or equal to 1000000")
	}
	p.price, p.priceText = c, raw
	if err := checkRange("validity_value", p.Value, true, 1, 100_000); err != nil {
		return err
	}
	if p.Unit == nil {
		return invalid("validity_unit", "Field required")
	}
	if !units[*p.Unit] {
		return invalid("validity_unit", "Input should be 'minutes', 'hours', 'days' or 'months'")
	}
	if err := checkRange("shared_users", p.Shared, false, 1, 100); err != nil {
		return err
	}
	if err := checkRange("data_limit_mb", p.DataMB, false, 1, 100_000_000); err != nil {
		return err
	}
	if p.Pool != nil && (len([]rune(*p.Pool)) > 40 || !poolName.MatchString(*p.Pool)) {
		if len([]rune(*p.Pool)) > 40 {
			return invalid("address_pool", "String should have at most 40 characters")
		}
		return invalid("address_pool", "String should match pattern '^[A-Za-z0-9_.-]*$'")
	}
	if p.RouterIDs != nil {
		if len(*p.RouterIDs) > 500 {
			return invalid("router_ids", "List should have at most 500 items after validation")
		}
		for i, id := range *p.RouterIDs {
			if !isUUID(id) {
				return invalid(fmt.Sprintf("router_ids.%d", i), "Input should be a valid UUID")
			}
			(*p.RouterIDs)[i] = strings.ToLower(id)
		}
	}
	// defaults, then the shape rules
	def := func(b **bool) {
		if *b == nil {
			v := true
			*b = &v
		}
	}
	def(&p.Active)
	def(&p.AllRouters)
	def(&p.Broadcasts)
	for _, v := range []**string{&p.Description, &p.Pool} {
		if *v == nil {
			*v = new(string)
		}
	}
	if p.Shared == nil {
		one := 1
		p.Shared = &one
	}
	if p.RouterIDs == nil {
		p.RouterIDs = &[]string{}
	}
	if !*p.AllRouters && len(*p.RouterIDs) == 0 {
		return invalid("non_field", "Choose at least one router, or offer the package on all routers.")
	}
	if *p.Kind == "pppoe" { // hotspot-only settings
		one := 1
		p.Shared, p.DataMB = &one, nil
	} else {
		p.Pool = new(string)
	}
	return nil
}

// apply checks the speed and the routers belong to the ISP and serve this kind of customer.
func (s *Server) applyPackage(ctx context.Context, isp string, in *packageIn) ([]string, error) {
	var ok bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM packages_bandwidth WHERE isp_id = $1 AND id = $2)`, isp, *in.BandwidthID).Scan(&ok); err != nil {
		return nil, err
	}
	if !ok {
		return nil, Fail(400, "validation_error", "Choose one of your bandwidth profiles.").With(map[string]any{"field": "bandwidth_id"})
	}
	if *in.AllRouters {
		return nil, nil
	}
	uniq := map[string]bool{}
	for _, id := range *in.RouterIDs {
		uniq[id] = true
	}
	rows, err := s.DB.Query(ctx, `SELECT id::text, mode FROM routers_router WHERE isp_id = $1 AND id = ANY($2::uuid[])`, isp, *in.RouterIDs)
	if err != nil {
		return nil, err
	}
	var ids []string
	serves := false
	for rows.Next() {
		var id, mode string
		if err := rows.Scan(&id, &mode); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
		serves = serves || mode == *in.Kind || mode == "both"
	}
	rows.Close()
	if len(ids) != len(uniq) {
		return nil, Fail(400, "validation_error", "One of the chosen routers doesn't exist.").With(map[string]any{"field": "router_ids"})
	}
	if !serves {
		return nil, Fail(400, "validation_error", "None of the chosen routers serve "+kindLabels[*in.Kind]+" customers.").
			With(map[string]any{"field": "router_ids"})
	}
	return ids, nil
}

func (s *Server) savePackage(r *Request) (int, any, error) {
	t, err := s.tenant(r, writeRoles...)
	if err != nil {
		return 0, nil, err
	}
	var in packageIn
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if err := in.check(); err != nil {
		return 0, nil, err
	}
	id, creating := r.PathValue("id"), r.Method == "POST"
	if !creating {
		cur, err := s.packageOf(r.Context(), t.ISP.ID, id)
		if err != nil {
			return 0, nil, err
		}
		if cur.Kind != *in.Kind {
			return 0, nil, Fail(400, "validation_error", "A package can't switch between hotspot and PPPoE. Create a new one instead.").
				With(map[string]any{"field": "kind"})
		}
	}
	routerIDs, err := s.applyPackage(r.Context(), t.ISP.ID, &in)
	if err != nil {
		return 0, nil, err
	}
	name, desc, pool := strings.TrimSpace(*in.Name), strings.TrimSpace(*in.Description), strings.TrimSpace(*in.Pool)
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		payload := map[string]any{"name": name, "price": in.priceText}
		action := "package.updated"
		if creating {
			action = "package.created"
			payload["kind"] = *in.Kind
			if err := q.QueryRow(r.Context(), `INSERT INTO packages_package (id, created_at, updated_at, kind, name, description, price,
					validity_value, validity_unit, shared_users, data_limit_mb, address_pool, is_active, all_routers, bandwidth_id, isp_id,
					allow_broadcasts)
				VALUES (gen_random_uuid(), now(), now(), $1, $2, $3, $4::numeric, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14) RETURNING id::text`,
				*in.Kind, name, desc, billing.Numeric(in.price), *in.Value, *in.Unit, *in.Shared, in.DataMB, pool, *in.Active, *in.AllRouters,
				*in.BandwidthID, t.ISP.ID, *in.Broadcasts).Scan(&id); err != nil {
				return err
			}
		} else if _, err := q.Exec(r.Context(), `UPDATE packages_package SET name = $3, description = $4, price = $5::numeric,
				validity_value = $6, validity_unit = $7, shared_users = $8, data_limit_mb = $9, address_pool = $10, is_active = $11,
				all_routers = $12, bandwidth_id = $13, allow_broadcasts = $14, updated_at = now() WHERE isp_id = $1 AND id = $2`,
			t.ISP.ID, id, name, desc, billing.Numeric(in.price), *in.Value, *in.Unit, *in.Shared, in.DataMB, pool, *in.Active,
			*in.AllRouters, *in.BandwidthID, *in.Broadcasts); err != nil {
			return err
		}
		if _, err := q.Exec(r.Context(), `DELETE FROM packages_package_routers WHERE package_id = $1 AND NOT (router_id = ANY($2::uuid[]))`,
			id, routerIDs); err != nil {
			return err
		}
		if _, err := q.Exec(r.Context(), `INSERT INTO packages_package_routers (package_id, router_id) SELECT $1, unnest($2::uuid[])
			ON CONFLICT DO NOTHING`, id, routerIDs); err != nil {
			return err
		}
		if err := s.auditIn(r, q, action, &t.ISP.ID, "Package", id, name, payload); err != nil {
			return err
		}
		return s.packagesChanged(r.Context(), q, t.ISP)
	})
	if uniqueOn(err, "package_unique_name_per_isp_kind") {
		return 0, nil, nameTaken(kindLabels[*in.Kind] + " package")
	}
	if err != nil {
		return 0, nil, err
	}
	s.afterPackagesChanged(t.ISP)
	p, err := s.packageOf(r.Context(), t.ISP.ID, id)
	if creating {
		return 201, p, err
	}
	return 200, p, err
}

// Stop or resume selling a package. Existing customers keep it, so routers are not touched.
func (s *Server) setPackageActive(r *Request) (int, any, error) {
	t, err := s.tenant(r, writeRoles...)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Active *bool `json:"is_active"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if in.Active == nil {
		return 0, nil, invalid("is_active", "Field required")
	}
	p, err := s.packageOf(r.Context(), t.ISP.ID, r.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	action := "package.deactivated"
	if *in.Active {
		action = "package.activated"
	}
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		if _, err := q.Exec(r.Context(), `UPDATE packages_package SET is_active = $2, updated_at = now() WHERE id = $1`, p.ID, *in.Active); err != nil {
			return err
		}
		return s.auditIn(r, q, action, &t.ISP.ID, "Package", p.ID, p.Name, map[string]any{"name": p.Name})
	})
	if err != nil {
		return 0, nil, err
	}
	Forget("portal:" + t.ISP.Slug) // the hotspot page stops (or starts) offering it at once
	p.Active = *in.Active
	return 200, p, nil
}

func (s *Server) deletePackage(r *Request) (int, any, error) {
	t, err := s.tenant(r, writeRoles...)
	if err != nil {
		return 0, nil, err
	}
	p, err := s.packageOf(r.Context(), t.ISP.ID, r.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	var using int
	var vouchers bool
	if err := s.DB.QueryRow(r.Context(), `SELECT (SELECT count(*) FROM subscribers_subscriber WHERE isp_id = $1 AND package_id = $2 AND expires_at > now()),
		EXISTS (SELECT 1 FROM subscribers_voucher WHERE package_id = $2) OR EXISTS (SELECT 1 FROM subscribers_voucherbatch WHERE package_id = $2)`,
		t.ISP.ID, p.ID).Scan(&using, &vouchers); err != nil {
		return 0, nil, err
	}
	if using > 0 {
		who := " is"
		if using != 1 {
			who = "s are"
		}
		return 0, nil, conflict("package_in_use", fmt.Sprintf("%d customer%s using this package right now, so it can't be deleted. "+
			"Pause it to stop new sales; delete it once they've expired.", using, who))
	}
	if vouchers {
		return 0, nil, conflict("package_has_vouchers", "Vouchers were made for this package, so it's kept for their records. Pause it to stop new sales.")
	}
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		if err := s.auditIn(r, q, "package.deleted", &t.ISP.ID, "Package", p.ID, p.Name, map[string]any{"name": p.Name, "kind": p.Kind}); err != nil {
			return err
		}
		// what Django's on_delete rules did: history keeps the name, links are cleared
		for _, stmt := range []string{
			`UPDATE subscribers_subscriber SET package_id = NULL WHERE package_id = $1`,
			`UPDATE subscribers_subscription SET package_id = NULL WHERE package_id = $1`,
			`UPDATE devices_speedtest SET package_id = NULL WHERE package_id = $1`,
			`DELETE FROM packages_package_routers WHERE package_id = $1`,
			`DELETE FROM packages_package WHERE id = $1`,
		} {
			if _, err := q.Exec(r.Context(), stmt, p.ID); err != nil {
				return err
			}
		}
		return s.packagesChanged(r.Context(), q, t.ISP)
	})
	if err != nil {
		return 0, nil, err
	}
	s.afterPackagesChanged(t.ISP)
	return 204, nil, nil
}

// packagesChanged (inside the write's transaction) marks the ISP's routers out of date; syld's sync loop picks
// them up within seconds.
func (s *Server) packagesChanged(ctx context.Context, q pgx.Tx, isp *ISP) error {
	_, err := q.Exec(ctx, `UPDATE routers_router SET packages_changed_at = now() WHERE isp_id = $1`, isp.ID)
	return err
}

// afterPackagesChanged (after commit): the hotspot page shows the change at once.
func (s *Server) afterPackagesChanged(isp *ISP) { Forget("portal:" + isp.Slug) }

// ---- router sync -----------------------------------------------------------------------------------------------------

type syncRow struct {
	RouterID string `json:"router_id"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	Mode     string `json:"mode"`
	State    string `json:"state"`
	Error    string `json:"error"`
	SyncedAt any    `json:"synced_at"`
}

const syncCols = `SELECT id::text, name, status, mode, package_sync_error, packages_changed_at, packages_synced_at FROM routers_router `

func scanSync(row pgx.CollectableRow) (syncRow, error) {
	var x syncRow
	var changed time.Time
	var synced *time.Time
	err := row.Scan(&x.RouterID, &x.Name, &x.Status, &x.Mode, &x.Error, &changed, &synced)
	switch {
	case synced == nil || synced.Before(changed):
		x.State = "pending"
	case x.Error != "":
		x.State = "error"
	default:
		x.State = "synced"
	}
	x.SyncedAt = optTime(synced)
	return x, err
}

// Where each router stands with its package profiles.
func (s *Server) syncStatus(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(r.Context(), syncCols+`WHERE isp_id = $1 ORDER BY name LIMIT 500`, t.ISP.ID)
	if err != nil {
		return 0, nil, err
	}
	out, err := pgx.CollectRows(rows, scanSync)
	if out == nil {
		out = []syncRow{}
	}
	return 200, out, err
}

func (s *Server) syncNow(r *Request) (int, any, error) {
	t, err := s.tenant(r, "owner", "admin", "technician")
	if err != nil {
		return 0, nil, err
	}
	id := r.PathValue("id")
	if !isUUID(id) {
		return 0, nil, invalid("path.router_id", "Input should be a valid UUID")
	}
	var status string
	err = s.DB.QueryRow(r.Context(), `SELECT status FROM routers_router WHERE isp_id = $1 AND id = $2`, t.ISP.ID, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, notFound("Router not found.")
	}
	if err != nil {
		return 0, nil, err
	}
	if status != "online" {
		return 0, nil, Fail(400, "router_offline", "The router is not online. Packages are sent automatically once it is.")
	}
	// a full re-check even if it looked in sync: syld's sync loop takes it within seconds
	rows, err := s.DB.Query(r.Context(), `UPDATE routers_router SET packages_changed_at = now() WHERE id = $1
		RETURNING id::text, name, status, mode, package_sync_error, packages_changed_at, packages_synced_at`, id)
	if err != nil {
		return 0, nil, err
	}
	x, err := pgx.CollectExactlyOneRow(rows, scanSync)
	return 200, x, err
}
