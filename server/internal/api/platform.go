package api

// Platform → Overview, ISPs, onboarding, Tariff and plans (apps/tenancy/api.py, platform side), and opening an
// ISP account (public sign-up, or Syltech staff adding one). Each page is a fixed number of queries, whatever the
// number of ISPs. Who may open each section is the platform sections table.

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/unicode/norm"

	"syltech/internal/billing"
	"syltech/internal/messages"
	"syltech/internal/payments"
)

var ispStatuses = []string{"active", "suspended", "expired"}

func (s *Server) platformRoutes() {
	s.handle("GET /platform/stats", platAuth, s.platformStats)
	s.handle("GET /platform/tariff", platAuth, s.publicTariff)
	s.handle("PUT /platform/tariff", platAuth, s.putTariff)
	s.handle("GET /platform/tiers", platAuth, s.allTiers)
	s.handle("POST /platform/tiers", platAuth, s.createTier)
	s.handle("PATCH /platform/tiers/{id}", platAuth, s.updateTier)
	s.handle("GET /platform/isps", platAuth, s.listISPs)
	s.handle("POST /platform/isps", platAuth, s.addISP)
	s.handle("POST /platform/isps/{id}/invite", platAuth, s.reinviteOwner)
	s.handle("GET /platform/isps/{id}/setup", platAuth, s.ispSetup)
	s.handle("PATCH /platform/isps/{id}", platAuth, s.updateISP)
	s.handle("POST /platform/onboarding/{id}/handover", platAuth, s.handOver)
	s.handle("GET /platform/addon-pricing", platAuth, s.addonPricing)
	s.handle("PUT /platform/addon-pricing", platAuth, s.putAddonPricing)
	s.handle("POST /auth/register-isp", public, s.registerISP)
}

// ---- reading request values the way pydantic does ------------------------------------------------------------

// decimalIn reads a JSON number or numeric string as cents; nil when absent or null.
func decimalIn(field string, raw json.RawMessage, digits, places int, hi int64) (*int64, *Error) {
	v := strings.TrimSpace(string(raw))
	if v == "" || v == "null" {
		return nil, nil
	}
	if strings.HasPrefix(v, `"`) {
		_ = json.Unmarshal(raw, &v)
		v = strings.TrimSpace(v)
	}
	if _, err := strconv.ParseFloat(v, 64); err != nil || strings.ContainsAny(v, "eE") {
		return nil, invalid(field, "Input should be a valid decimal")
	}
	whole, frac, _ := strings.Cut(strings.TrimLeft(v, "+-"), ".")
	frac = strings.TrimRight(frac, "0")
	if len(frac) > places {
		return nil, invalid(field, "Decimal input should have no more than "+strconv.Itoa(places)+" decimal places")
	}
	if n := len(strings.TrimLeft(whole, "0")) + len(frac); n > digits {
		return nil, invalid(field, "Decimal input should have no more than "+strconv.Itoa(digits)+" digits in total")
	}
	c, err := billing.Cents(v)
	if err != nil {
		return nil, invalid(field, "Input should be a valid decimal")
	}
	if c < 0 {
		return nil, invalid(field, "Input should be greater than or equal to 0")
	}
	if hi > 0 && c > hi*100 {
		return nil, invalid(field, "Input should be less than or equal to "+strconv.FormatInt(hi, 10))
	}
	return &c, nil
}

// whenIn reads a date-time (ISO 8601; without an offset it's Nairobi time, as Django takes it).
func whenIn(field, v string) (time.Time, *Error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02"} {
		if layout == time.RFC3339Nano {
			if t, err := time.Parse(layout, v); err == nil {
				return t, nil
			}
			continue
		}
		if t, err := time.ParseInLocation(layout, v, messages.Nairobi); err == nil {
			return t, nil
		}
	}
	return time.Time{}, invalid(field, "Input should be a valid datetime")
}

// present: the JSON object has this key (null included): Django's exclude_unset.
func present(raw map[string]json.RawMessage, key string) bool { _, ok := raw[key]; return ok }

func isNull(v json.RawMessage) bool { return strings.TrimSpace(string(v)) == "null" }

// ---- overview -------------------------------------------------------------------------------------------------

func (s *Server) platformStats(r *Request) (int, any, error) {
	county := r.URL.Query().Get("county")
	ctx := r.Context()
	// the ISPs counted: all, or those with a router in the county (any router, switched on or not)
	const inCounty = `($1 = '' OR i.id IN (SELECT isp_id FROM routers_router WHERE county = $1))`
	var total, active, suspended, expired int
	if err := s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status = 'active'), count(*) FILTER (WHERE status = 'suspended'),
		count(*) FILTER (WHERE status = 'expired') FROM tenancy_isp i WHERE `+inCounty, county).Scan(&total, &active, &suspended, &expired); err != nil {
		return 0, nil, err
	}
	byTier := []map[string]any{}
	rows, err := s.DB.Query(ctx, `SELECT t.code, t.name, (SELECT count(*) FROM tenancy_isp i WHERE i.tier_id = t.id AND `+inCounty+`)
		FROM tenancy_tier t ORDER BY t.sort_order, t.price_monthly, t.id`, county)
	if err != nil {
		return 0, nil, err
	}
	for rows.Next() {
		var code, name string
		var n int
		if err := rows.Scan(&code, &name, &n); err != nil {
			rows.Close()
			return 0, nil, err
		}
		byTier = append(byTier, map[string]any{"code": code, "name": name, "isps": n})
	}
	rows.Close()
	var rTotal, rOnline, rDown, rWaiting int
	if err := s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status = 'online'), count(*) FILTER (WHERE status IN ('offline', 'error')),
		count(*) FILTER (WHERE status IN ('pending', 'connecting')) FROM routers_router WHERE enabled AND ($1 = '' OR county = $1)`,
		county).Scan(&rTotal, &rOnline, &rDown, &rWaiting); err != nil {
		return 0, nil, err
	}

	// revenue: active ISPs only; each pays the PPPoE tariff plus the hotspot tariff
	type row struct {
		id, name                   string
		subs, pppoe, hotspot, rtrs int
		fee                        int64
		priced                     bool
	}
	var list []*row
	rows, err = s.DB.Query(ctx, `SELECT i.id::text, i.name, (SELECT count(*) FROM routers_router r WHERE r.isp_id = i.id)
		FROM tenancy_isp i WHERE i.status = 'active' AND `+inCounty, county)
	if err != nil {
		return 0, nil, err
	}
	var ids []string
	for rows.Next() {
		x := &row{}
		if err := rows.Scan(&x.id, &x.name, &x.rtrs); err != nil {
			rows.Close()
			return 0, nil, err
		}
		list = append(list, x)
		ids = append(ids, x.id)
	}
	rows.Close()
	counts, err := s.activeCounts(ctx, ids)
	if err != nil {
		return 0, nil, err
	}
	tables, err := billing.LoadTariffs(ctx, s.DB)
	if err != nil {
		return 0, nil, err
	}
	bandISPs := map[string]map[int]int{"pppoe": {}, "hotspot": {}}
	var revenue int64
	anyPriced := false
	for _, x := range list {
		c := counts[x.id]
		pppoe, hotspot, fee, _ := billing.Bill(c, tables)
		x.pppoe, x.hotspot, x.subs, x.fee = c["pppoe"], c["hotspot"], pppoe.Count+hotspot.Count, fee
		x.priced = pppoe.Band != nil || hotspot.Band != nil
		anyPriced = anyPriced || x.priced
		revenue += fee
		for kind, l := range map[string]billing.Line{"pppoe": pppoe, "hotspot": hotspot} {
			if l.Band != nil {
				bandISPs[kind][l.Band.Start]++
			}
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.fee != b.fee {
			return a.fee > b.fee
		}
		if a.subs != b.subs {
			return a.subs > b.subs
		}
		return a.rtrs > b.rtrs
	})
	top := []map[string]any{}
	subsTotal := 0
	for i, x := range list {
		subsTotal += x.subs
		if i < 8 {
			top = append(top, map[string]any{"id": x.id, "name": x.name, "subscribers": x.subs, "pppoe": x.pppoe, "hotspot": x.hotspot,
				"routers": x.rtrs, "monthly_fee": decimalOrZero(x.fee, x.priced)})
		}
	}
	byBand := map[string]any{}
	for _, kind := range []string{"pppoe", "hotspot"} {
		out := []map[string]any{}
		for _, b := range tables[kind] {
			out = append(out, map[string]any{"start": b.Start, "up_to": b.UpTo, "monthly_fee": billing.Numeric(b.Fee),
				"per_subscriber": billing.Numeric(b.PerSub), "isps": bandISPs[kind][b.Start]})
		}
		byBand[kind] = out
	}

	// sign-ups per Nairobi day, the last 30 days
	today := time.Now().In(messages.Nairobi)
	since := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, messages.Nairobi).AddDate(0, 0, -29)
	perDay := map[string]int{}
	rows, err = s.DB.Query(ctx, `SELECT to_char(i.created_at AT TIME ZONE 'Africa/Nairobi', 'YYYY-MM-DD') d, count(*) FROM tenancy_isp i
		WHERE i.created_at >= $2 AND `+inCounty+` GROUP BY d`, county, since)
	if err != nil {
		return 0, nil, err
	}
	for rows.Next() {
		var d string
		var n int
		if err := rows.Scan(&d, &n); err != nil {
			rows.Close()
			return 0, nil, err
		}
		perDay[d] = n
	}
	rows.Close()
	signups := make([]int, 30)
	for d := range signups {
		signups[d] = perDay[since.AddDate(0, 0, d).Format(time.DateOnly)]
	}
	counties := []map[string]any{}
	rows, err = s.DB.Query(ctx, `SELECT r.county, count(DISTINCT r.isp_id) n, count(DISTINCT r.isp_id) FILTER (WHERE i.status = 'active')
		FROM routers_router r JOIN tenancy_isp i ON i.id = r.isp_id WHERE r.county <> '' GROUP BY r.county ORDER BY n DESC, r.county`)
	if err != nil {
		return 0, nil, err
	}
	for rows.Next() {
		var name string
		var n, a int
		if err := rows.Scan(&name, &n, &a); err != nil {
			rows.Close()
			return 0, nil, err
		}
		counties = append(counties, map[string]any{"name": name, "isps": n, "isps_active": a})
	}
	rows.Close()
	return 200, map[string]any{"isps_total": total, "isps_active": active, "isps_suspended": suspended, "isps_expired": expired,
		"by_tier": byTier, "routers_total": rTotal, "routers_online": rOnline, "routers_down": rDown, "routers_waiting": rWaiting,
		"subscribers_total": subsTotal, "monthly_revenue": decimalOrZero(revenue, anyPriced), "currency": "KES",
		"by_band": byBand, "signups_30d": signups, "counties": counties, "top_isps": top}, rows.Err()
}

// ---- tariff ---------------------------------------------------------------------------------------------------

func (s *Server) putTariff(r *Request) (int, any, error) {
	var in struct {
		Kind  *string           `json:"kind"`
		Bands []json.RawMessage `json:"bands"`
	}
	var raw map[string]json.RawMessage
	if err := r.decode(&raw); err != nil {
		return 0, nil, err
	}
	_ = json.Unmarshal(raw["kind"], &in.Kind)
	f := map[string]string{}
	switch {
	case in.Kind == nil:
		f["kind"] = "Field required"
	case *in.Kind != "pppoe" && *in.Kind != "hotspot":
		f["kind"] = "Input should be 'pppoe' or 'hotspot'"
	}
	type bandIn struct {
		upTo        *int
		fee, perSub int64
	}
	var bands []bandIn
	switch b, ok := raw["bands"]; {
	case !ok:
		f["bands"] = "Field required"
	case json.Unmarshal(b, &in.Bands) != nil:
		f["bands"] = "Input should be a valid list"
	case len(in.Bands) < 1:
		f["bands"] = "List should have at least 1 item after validation, not 0"
	case len(in.Bands) > 50:
		f["bands"] = "List should have at most 50 items after validation, not " + strconv.Itoa(len(in.Bands))
	default:
		for i, rb := range in.Bands {
			at := "bands." + strconv.Itoa(i) + "."
			var m map[string]json.RawMessage
			if json.Unmarshal(rb, &m) != nil {
				f["bands."+strconv.Itoa(i)] = "Input should be a valid dictionary or object to extract fields from"
				continue
			}
			var b bandIn
			if v, ok := m["up_to"]; ok && !isNull(v) {
				var n int
				switch {
				case json.Unmarshal(v, &n) != nil:
					f[at+"up_to"] = "Input should be a valid integer"
				case n < 1:
					f[at+"up_to"] = "Input should be greater than or equal to 1"
				case n > 10_000_000:
					f[at+"up_to"] = "Input should be less than or equal to 10000000"
				default:
					b.upTo = &n
				}
			}
			if v, ok := m["monthly_fee"]; !ok {
				f[at+"monthly_fee"] = "Field required"
			} else if c, e := decimalIn(at+"monthly_fee", v, 12, 2, 0); e != nil {
				f[at+"monthly_fee"] = e.Message
			} else if c == nil {
				f[at+"monthly_fee"] = "Decimal input should be an integer, float, string or Decimal object"
			} else {
				b.fee = *c
			}
			if c, e := decimalIn(at+"per_subscriber", m["per_subscriber"], 10, 2, 0); e != nil {
				f[at+"per_subscriber"] = e.Message
			} else if c != nil {
				b.perSub = *c
			}
			bands = append(bands, b)
		}
	}
	if len(f) > 0 {
		return 0, nil, fieldErrors(f, "kind", "bands")
	}
	// one table: only the last band may be "and above", each ends higher than the one before
	prev := -1
	for i, b := range bands {
		if b.upTo == nil {
			if i != len(bands)-1 {
				return 0, nil, Fail(400, "invalid_tariff", `Only the last band can be "and above".`).With(map[string]any{"row": i})
			}
			continue
		}
		if *b.upTo <= prev {
			return 0, nil, Fail(400, "invalid_tariff", "Each band must end higher than the one before it.").With(map[string]any{"row": i})
		}
		prev = *b.upTo
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var before []byte
		if err := tx.QueryRow(ctx, `SELECT COALESCE(json_agg(json_build_object('up_to', up_to, 'monthly_fee', monthly_fee::text,
			'per_subscriber', per_subscriber::text) ORDER BY up_to ASC NULLS LAST), '[]') FROM tenancy_tariffband WHERE kind = $1`,
			*in.Kind).Scan(&before); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM tenancy_tariffband WHERE kind = $1`, *in.Kind); err != nil {
			return err
		}
		to := []map[string]any{}
		for _, b := range bands {
			if _, err := tx.Exec(ctx, `INSERT INTO tenancy_tariffband (updated_at, kind, up_to, monthly_fee, per_subscriber, currency)
				VALUES (now(), $1, $2, $3::numeric, $4::numeric, 'KES')`, *in.Kind, b.upTo, billing.Numeric(b.fee), billing.Numeric(b.perSub)); err != nil {
				return err
			}
			to = append(to, map[string]any{"up_to": b.upTo, "monthly_fee": billing.Numeric(b.fee), "per_subscriber": billing.Numeric(b.perSub)})
		}
		return s.auditIn(r, tx, "tariff.updated", nil, "", "", "", map[string]any{"kind": *in.Kind, "from": json.RawMessage(before), "to": to})
	})
	if err != nil {
		return 0, nil, err
	}
	return s.publicTariff(r)
}

// ---- plans ----------------------------------------------------------------------------------------------------

func (s *Server) allTiers(r *Request) (int, any, error) {
	out, err := s.tiers(r.Context(), "")
	return 200, out, err
}

var (
	tierCode = regexp.MustCompile(`^[a-z0-9-]+$`)
	slugDrop = regexp.MustCompile(`[^\w\s-]`)
	slugJoin = regexp.MustCompile(`[-\s]+`)
)

// tierFields reads a plan's fields; create says which are required and which defaults apply.
type tierFields struct {
	set    map[string]any
	order  []string
	errors map[string]string
}

func (t *tierFields) put(k string, v any) {
	if _, ok := t.set[k]; !ok {
		t.order = append(t.order, k)
	}
	t.set[k] = v
}

func readTier(raw map[string]json.RawMessage, create bool) *tierFields {
	t := &tierFields{set: map[string]any{}, errors: map[string]string{}}
	text := func(k string, lo, hi int, must bool) {
		v, ok := raw[k]
		if !ok || (isNull(v) && !create) {
			if must {
				t.errors[k] = "Field required"
			}
			return
		}
		var s string
		if json.Unmarshal(v, &s) != nil {
			t.errors[k] = "Input should be a valid string"
			return
		}
		if e := required(k, s, lo, hi); e != nil {
			t.errors[k] = e.Message
			return
		}
		t.put(k, s)
	}
	optInt := func(k string, lo int) {
		v, ok := raw[k]
		if !ok {
			return
		}
		if isNull(v) {
			t.put(k, nil)
			return
		}
		var n int
		if json.Unmarshal(v, &n) != nil {
			t.errors[k] = "Input should be a valid integer"
			return
		}
		if n < lo {
			t.errors[k] = "Input should be greater than or equal to " + strconv.Itoa(lo)
			return
		}
		t.put(k, n)
	}
	flag := func(k string) {
		v, ok := raw[k]
		if !ok || isNull(v) {
			return
		}
		var b bool
		if json.Unmarshal(v, &b) != nil {
			t.errors[k] = "Input should be a valid boolean"
			return
		}
		t.put(k, b)
	}
	if create {
		if v, ok := raw["code"]; !ok {
			t.errors["code"] = "Field required"
		} else {
			var c string
			switch {
			case json.Unmarshal(v, &c) != nil:
				t.errors["code"] = "Input should be a valid string"
			case required("code", c, 2, 40) != nil:
				t.errors["code"] = required("code", c, 2, 40).Message
			case !tierCode.MatchString(c):
				t.errors["code"] = "String should match pattern '^[a-z0-9-]+$'"
			default:
				t.put("code", c)
			}
		}
	}
	text("name", 2, 80, create)
	if v, ok := raw["description"]; ok && !isNull(v) {
		var d string
		if json.Unmarshal(v, &d) != nil {
			t.errors["description"] = "Input should be a valid string"
		} else {
			t.put("description", d)
		}
	}
	if c, e := decimalIn("price_monthly", raw["price_monthly"], 10, 2, 0); e != nil {
		t.errors["price_monthly"] = e.Message
	} else if c != nil {
		t.put("price_monthly", billing.Numeric(*c))
	}
	optInt("trial_days", 1)
	optInt("max_routers", 0)
	optInt("max_subscribers", 0)
	optInt("max_staff", 1)
	if v, ok := raw["features"]; ok && !isNull(v) {
		var m map[string]any
		if json.Unmarshal(v, &m) != nil {
			t.errors["features"] = "Input should be a valid dictionary"
		} else {
			t.put("features", m)
		}
	}
	if !create {
		flag("is_default_signup")
	}
	flag("is_public")
	flag("is_active")
	if v, ok := raw["sort_order"]; ok && !isNull(v) {
		var n int
		if json.Unmarshal(v, &n) != nil {
			t.errors["sort_order"] = "Input should be a valid integer"
		} else {
			t.put("sort_order", n)
		}
	}
	return t
}

var tierOrder = []string{"code", "name", "description", "price_monthly", "trial_days", "max_routers", "max_subscribers",
	"max_staff", "features", "is_default_signup", "is_public", "is_active", "sort_order"}

func (s *Server) createTier(r *Request) (int, any, error) {
	var raw map[string]json.RawMessage
	if err := r.decode(&raw); err != nil {
		return 0, nil, err
	}
	in := readTier(raw, true)
	if len(in.errors) > 0 {
		return 0, nil, fieldErrors(in.errors, tierOrder...)
	}
	v := func(k string, def any) any {
		if x, ok := in.set[k]; ok {
			return x
		}
		return def
	}
	ctx := r.Context()
	var out *tierOut
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var id int64
		err := tx.QueryRow(ctx, `INSERT INTO tenancy_tier (created_at, updated_at, code, name, description, price_monthly, currency,
			trial_days, max_routers, max_subscribers, max_staff, features, is_default_signup, is_public, is_active, sort_order)
			VALUES (now(), now(), $1, $2, $3, $4::numeric, 'KES', $5, $6, $7, $8, $9, false, $10, $11, $12) RETURNING id`,
			in.set["code"], in.set["name"], v("description", ""), v("price_monthly", "0"), v("trial_days", nil), v("max_routers", nil),
			v("max_subscribers", nil), v("max_staff", nil), v("features", map[string]any{}), v("is_public", true), v("is_active", true),
			v("sort_order", 0)).Scan(&id)
		if isUniqueViolation(err) {
			return conflict("code_taken", "A plan with this code already exists.")
		}
		if err != nil {
			return err
		}
		if out, err = scanTier(tx.QueryRow(ctx, `SELECT `+tierCols+` FROM tenancy_tier t WHERE t.id = $1`, id)); err != nil {
			return err
		}
		payload := map[string]any{"code": out.Code, "name": out.Name, "description": out.Description, "price_monthly": out.Price,
			"trial_days": out.TrialDays, "max_routers": out.MaxRouters, "max_subscribers": out.MaxSubscribers, "max_staff": out.MaxStaff,
			"features": out.Features, "is_public": out.IsPublic, "is_active": out.IsActive, "sort_order": out.SortOrder}
		return s.auditIn(r, tx, "tier.created", nil, "Tier", strconv.FormatInt(id, 10), out.Name, payload)
	})
	if err != nil {
		return 0, nil, err
	}
	return 201, out, nil
}

func (s *Server) updateTier(r *Request) (int, any, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, nil, invalid("path.tier_id", "Input should be a valid integer, unable to parse string as an integer")
	}
	var raw map[string]json.RawMessage
	if err := r.decode(&raw); err != nil {
		return 0, nil, err
	}
	in := readTier(raw, false)
	if len(in.errors) > 0 {
		return 0, nil, fieldErrors(in.errors, tierOrder...)
	}
	ctx := r.Context()
	var out *tierOut
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `SELECT name FROM tenancy_tier WHERE id = $1 FOR UPDATE`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("No such plan.")
		}
		if err != nil {
			return err
		}
		if in.set["is_default_signup"] == true { // one default plan for sign-ups
			if _, err := tx.Exec(ctx, `UPDATE tenancy_tier SET is_default_signup = false, updated_at = now()
				WHERE is_default_signup AND id <> $1`, id); err != nil {
				return err
			}
		}
		// one statement: each field is changed only when it was sent ($n+1 says whether)
		has := func(k string) bool { _, ok := in.set[k]; return ok }
		if _, err := tx.Exec(ctx, `UPDATE tenancy_tier SET
			name = CASE WHEN $2 THEN $3 ELSE name END, description = CASE WHEN $4 THEN $5 ELSE description END,
			price_monthly = CASE WHEN $6 THEN $7::numeric ELSE price_monthly END, trial_days = CASE WHEN $8 THEN $9 ELSE trial_days END,
			max_routers = CASE WHEN $10 THEN $11 ELSE max_routers END, max_subscribers = CASE WHEN $12 THEN $13 ELSE max_subscribers END,
			max_staff = CASE WHEN $14 THEN $15 ELSE max_staff END, features = CASE WHEN $16 THEN $17::jsonb ELSE features END,
			is_default_signup = CASE WHEN $18 THEN $19 ELSE is_default_signup END, is_public = CASE WHEN $20 THEN $21 ELSE is_public END,
			is_active = CASE WHEN $22 THEN $23 ELSE is_active END, sort_order = CASE WHEN $24 THEN $25 ELSE sort_order END,
			updated_at = now() WHERE id = $1`, id,
			has("name"), in.set["name"], has("description"), in.set["description"], has("price_monthly"), in.set["price_monthly"],
			has("trial_days"), in.set["trial_days"], has("max_routers"), in.set["max_routers"], has("max_subscribers"), in.set["max_subscribers"],
			has("max_staff"), in.set["max_staff"], has("features"), in.set["features"], has("is_default_signup"), in.set["is_default_signup"],
			has("is_public"), in.set["is_public"], has("is_active"), in.set["is_active"], has("sort_order"), in.set["sort_order"]); err != nil {
			return err
		}
		if out, err = scanTier(tx.QueryRow(ctx, `SELECT `+tierCols+` FROM tenancy_tier t WHERE t.id = $1`, id)); err != nil {
			return err
		}
		return s.auditIn(r, tx, "tier.updated", nil, "Tier", strconv.FormatInt(id, 10), out.Name, in.set)
	})
	if err != nil {
		return 0, nil, err
	}
	return 200, out, nil
}

// ---- ISPs -----------------------------------------------------------------------------------------------------

type ispRow struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Email       string `json:"email"`
	Phone       string `json:"phone"`
	Status      string `json:"status"`
	TierCode    string `json:"tier_code"`
	TierName    string `json:"tier_name"`
	OwnerEmail  string `json:"owner_email"`
	TierExpires *Time  `json:"tier_expires_at"`
	Created     Time   `json:"created_at"`
	OwnerJoined bool   `json:"owner_joined"`
	TrialEnds   *Time  `json:"trial_ends_at"`
	PaidAt      *Time  `json:"paid_at"`
	TrialOver   bool   `json:"trial_over"`

	ownerID, ownerName string
}

const ispRowCols = `i.id::text, i.name, i.slug, i.email, i.phone, i.status, t.code, t.name, u.email, i.tier_expires_at, i.created_at,
	u.password, i.trial_ends_at, i.paid_at, u.id::text, u.full_name
	FROM tenancy_isp i JOIN tenancy_tier t ON t.id = i.tier_id JOIN accounts_user u ON u.id = i.owner_id`

func scanISPRow(row pgx.Row) (*ispRow, error) {
	x := &ispRow{}
	var pw string
	var expires, trial, paid *time.Time
	var created time.Time
	if err := row.Scan(&x.ID, &x.Name, &x.Slug, &x.Email, &x.Phone, &x.Status, &x.TierCode, &x.TierName, &x.OwnerEmail, &expires, &created,
		&pw, &trial, &paid, &x.ownerID, &x.ownerName); err != nil {
		return nil, err
	}
	x.TierExpires, x.Created, x.OwnerJoined, x.TrialEnds, x.PaidAt = timePtr(expires), Time(created), usable(pw), timePtr(trial), timePtr(paid)
	x.TrialOver = paid == nil && trial != nil && !trial.After(time.Now())
	return x, nil
}

func (s *Server) ispRowByID(ctx context.Context, q querier, id string) (*ispRow, error) {
	x, err := scanISPRow(q.QueryRow(ctx, `SELECT `+ispRowCols+` WHERE i.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("ISP not found.")
	}
	return x, err
}

func pathISP(r *Request) (string, error) {
	id := r.PathValue("id")
	if !isUUID(id) {
		return "", invalid("path.isp_id", "Input should be a valid UUID")
	}
	return id, nil
}

func (s *Server) listISPs(r *Request) (int, any, error) {
	q := r.URL.Query()
	status := q.Get("status")
	if status != "" && !contains(ispStatuses, status) {
		return 0, nil, invalid("status", "Input should be 'active', 'suspended' or 'expired'")
	}
	page, err := r.queryInt("page", 1, 1, math32)
	if err != nil {
		return 0, nil, err
	}
	size, err := r.queryInt("page_size", 25, 1, 100)
	if err != nil {
		return 0, nil, err
	}
	search, tier := strings.ToLower(q.Get("q")), q.Get("tier")
	ctx := r.Context()
	// a small table (one row per ISP): a substring match needs no index
	const where = ` WHERE ($1 = '' OR strpos(lower(i.name), $1) > 0 OR strpos(lower(i.email), $1) > 0 OR strpos(lower(i.phone), $1) > 0
		OR strpos(lower(i.slug), $1) > 0) AND ($2 = '' OR i.status = $2) AND ($3 = '' OR t.code = $3)`
	var total int
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM tenancy_isp i JOIN tenancy_tier t ON t.id = i.tier_id`+where,
		search, status, tier).Scan(&total); err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT `+ispRowCols+where+` ORDER BY i.created_at DESC LIMIT $4 OFFSET $5`,
		search, status, tier, size, (page-1)*size)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	items := []*ispRow{}
	for rows.Next() {
		x, err := scanISPRow(rows)
		if err != nil {
			return 0, nil, err
		}
		items = append(items, x)
	}
	return 200, map[string]any{"items": items, "total": total, "page": page, "page_size": size}, rows.Err()
}

const math32 = 1<<31 - 1

// newISP is an account being opened (sign-up or Syltech staff).
type newISP struct {
	ispName, ownerName, email, phone string
	password                         *string // nil: the owner gets an invitation and chooses one
	addons                           []string
	tierID                           *int64
	byPlatform, paid                 bool
	trialMinutes                     *int
}

// slugify is Django's: accents dropped, anything but letters, digits, spaces and hyphens removed, lower case,
// runs of spaces and hyphens become one hyphen.
func slugify(v string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(v) {
		if r < 128 {
			b.WriteRune(r)
		}
	}
	v = strings.ToLower(b.String())
	v = slugDrop.ReplaceAllString(v, "")
	v = slugJoin.ReplaceAllString(v, "-")
	return strings.Trim(v, "-_")
}

// openISP makes the owner, the ISP on its plan and the owner's membership, atomically.
func (s *Server) openISP(r *Request, n newISP) (userID, ispID string, err error) {
	ctx := r.Context()
	n.email = strings.ToLower(strings.TrimSpace(n.email))
	var taken bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM accounts_user WHERE email = $1)`, n.email).Scan(&taken); err != nil {
		return "", "", err
	}
	if taken {
		return "", "", conflict("email_taken", "An account with this email already exists. Try signing in.")
	}
	var tierID int64
	var tierCode string
	var trialDays *int
	if n.tierID != nil {
		err = s.DB.QueryRow(ctx, `SELECT id, code, trial_days FROM tenancy_tier WHERE id = $1`, *n.tierID).Scan(&tierID, &tierCode, &trialDays)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", notFound("No such plan.")
		}
	} else {
		err = s.DB.QueryRow(ctx, `SELECT id, code, trial_days FROM tenancy_tier WHERE is_default_signup AND is_active LIMIT 1`).Scan(&tierID, &tierCode, &trialDays)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", Fail(503, "no_signup_tier", "Sign-up is not available right now.")
		}
	}
	if err != nil {
		return "", "", err
	}
	// free trial: the platform default (Platform → Site content → Sign-up) unless staff set one; none when paid
	minutes := 5 * 24 * 60
	if n.trialMinutes != nil {
		minutes = *n.trialMinutes
	} else if err := s.DB.QueryRow(ctx, `SELECT trial_minutes FROM content_directory WHERE id = 1`).Scan(&minutes); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", "", err
	}
	now := time.Now()
	var trialEnds, paidAt, tierExpires *time.Time
	if !n.paid && minutes > 0 {
		t := now.Add(time.Duration(minutes) * time.Minute)
		trialEnds = &t
	}
	if n.paid {
		paidAt = &now
	}
	if trialDays != nil && *trialDays > 0 {
		t := now.AddDate(0, 0, *trialDays)
		tierExpires = &t
	}
	pw := unusablePassword()
	if n.password != nil {
		if pw, err = s.hashPassword(ctx, *n.password); err != nil {
			return "", "", err
		}
	}
	addons := map[string]bool{}
	for _, a := range addonNames {
		addons[a] = contains(n.addons, a)
	}
	base := slugify(n.ispName)
	if len(base) > 50 {
		base = base[:50]
	}
	if base == "" {
		base = "isp"
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		slug := base
		var used bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenancy_isp WHERE slug = $1)`, base).Scan(&used); err != nil {
			return err
		}
		if used {
			tail, err := randomFrom("abcdefghijkmnpqrstuvwxyz23456789", 5)
			if err != nil {
				return err
			}
			slug = base + "-" + tail
		}
		if err := tx.QueryRow(ctx, `INSERT INTO accounts_user (id, password, is_superuser, email, full_name, phone, is_active, is_staff,
			is_platform_admin, date_joined, token_version, tour, platform_role)
			VALUES (gen_random_uuid(), $1, false, $2, $3, $4, true, false, false, now(), 0, '{}', '') RETURNING id::text`,
			pw, n.email, strings.TrimSpace(n.ownerName), n.phone).Scan(&userID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO tenancy_isp (created_at, updated_at, id, name, slug, email, phone, country, status,
			tier_started_at, tier_expires_at, owner_id, tier_id, addons, notify_prefs, wifi_name, paid_at, trial_ends_at)
			VALUES ($1, $1, gen_random_uuid(), $2, $3, $4, $5, 'KE', 'active', $1, $6, $7, $8, $9, '{}', '', $10, $11) RETURNING id::text`,
			now, strings.TrimSpace(n.ispName), slug, n.email, n.phone, tierExpires, userID, tierID, addons, paidAt, trialEnds).Scan(&ispID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO tenancy_membership (created_at, updated_at, role, is_active, isp_id, user_id)
			VALUES (now(), now(), 'owner', true, $1, $2)`, ispID, userID); err != nil {
			return err
		}
		sorted := append([]string{}, n.addons...)
		sort.Strings(sorted)
		var ends any
		if trialEnds != nil {
			ends = pyISO(*trialEnds)
		}
		payload := map[string]any{"tier": tierCode, "addons": sorted, "by_platform": n.byPlatform, "paid": n.paid, "trial_ends": ends}
		actor := r.User
		if !n.byPlatform {
			r.User = &User{ID: userID} // a new owner signs themselves up
		}
		err := s.auditIn(r, tx, "isp.registered", &ispID, "ISP", ispID, strings.TrimSpace(n.ispName), payload)
		r.User = actor
		return err
	})
	if isUniqueViolation(err) { // the same email or name, twice at once
		return "", "", conflict("email_taken", "An account with this email already exists. Try signing in.")
	}
	return userID, ispID, err
}

type openIn struct {
	ISPName, OwnerName, Email, Phone *string
	Password                         *string
	Addons                           json.RawMessage
	TierID                           json.RawMessage
	Paid                             *bool
	TrialMinutes                     json.RawMessage
}

// readOpen validates sign-up (password given) and staff adding an ISP (tier, paid, trial instead).
func readOpen(raw map[string]json.RawMessage, staff bool) (newISP, error) {
	f := map[string]string{}
	var n newISP
	str := func(k string, lo, hi int) string {
		v, ok := raw[k]
		var s string
		if !ok {
			f[k] = "Field required"
		} else if json.Unmarshal(v, &s) != nil {
			f[k] = "Input should be a valid string"
		} else if e := required(k, s, lo, hi); e != nil {
			f[k] = e.Message
		}
		return s
	}
	n.ispName = str("isp_name", 2, 120)
	ownerMax := 150
	if staff {
		ownerMax = 120
	}
	n.ownerName = str("owner_name", 2, ownerMax)
	if v, ok := raw["email"]; !ok {
		f["email"] = "Field required"
	} else {
		var e string
		if json.Unmarshal(v, &e) != nil {
			f["email"] = "Input should be a valid string"
		} else if a, er := email("email", e); er != nil || reservedDomain(a) {
			f["email"] = "value is not a valid email address"
		} else {
			n.email = a
		}
	}
	if v, ok := raw["phone"]; !ok {
		f["phone"] = "Field required"
	} else {
		var p string
		if json.Unmarshal(v, &p) != nil {
			f["phone"] = "Input should be a valid string"
		} else if staff { // as Django's staff form stores it: 2547XXXXXXXX (the M-Pesa format)
			if np := payments.NormalizePhone(p); np != "" {
				n.phone = np
			} else {
				f["phone"] = "Enter a Kenyan mobile number, e.g. 0712 345 678."
			}
		} else if np, ok := normalizePhone(p); ok {
			n.phone = np
		} else {
			f["phone"] = "Enter a valid " + phoneHelp + "."
		}
	}
	if !staff {
		pw := str("password", 8, 128)
		n.password = &pw
	}
	if v, ok := raw["addons"]; ok && !isNull(v) {
		var list []string
		if json.Unmarshal(v, &list) != nil {
			f["addons"] = "Input should be a valid list"
		} else if len(list) > 3 {
			f["addons"] = "List should have at most 3 items after validation, not " + strconv.Itoa(len(list))
		} else {
			for i, a := range list {
				if a != "sms" && a != "vouchers" && a != "reports" {
					f["addons."+strconv.Itoa(i)] = "Input should be 'sms', 'vouchers' or 'reports'"
				}
			}
			n.addons = list
		}
	}
	if staff {
		if v, ok := raw["tier_id"]; ok && !isNull(v) {
			var id int64
			if json.Unmarshal(v, &id) != nil {
				f["tier_id"] = "Input should be a valid integer"
			} else if id != 0 {
				n.tierID = &id
			}
		}
		if v, ok := raw["paid"]; ok && !isNull(v) {
			if json.Unmarshal(v, &n.paid) != nil {
				f["paid"] = "Input should be a valid boolean"
			}
		}
		if v, ok := raw["trial_minutes"]; ok && !isNull(v) {
			var m int
			switch {
			case json.Unmarshal(v, &m) != nil:
				f["trial_minutes"] = "Input should be a valid integer"
			case m < 1:
				f["trial_minutes"] = "Input should be greater than or equal to 1"
			case m > 365*24*60:
				f["trial_minutes"] = "Input should be less than or equal to 525600"
			default:
				n.trialMinutes = &m
			}
		}
	}
	if len(f) > 0 {
		return n, fieldErrors(f, "isp_name", "owner_name", "email", "phone", "password", "addons", "tier_id", "paid", "trial_minutes")
	}
	n.byPlatform = staff
	return n, nil
}

func (s *Server) registerISP(r *Request) (int, any, error) {
	var raw map[string]json.RawMessage
	if err := r.decode(&raw); err != nil {
		return 0, nil, err
	}
	n, err := readOpen(raw, false)
	if err != nil {
		return 0, nil, err
	}
	open := true
	if err := s.DB.QueryRow(r.Context(), `SELECT open_signup FROM content_directory WHERE id = 1`).Scan(&open); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, err
	}
	if !open {
		return 0, nil, Fail(403, "signup_closed", "Sign-up is by invitation. Contact Syltech and we'll set up your account.")
	}
	if err := r.limit("register", r.ip, 10, time.Hour); err != nil {
		return 0, nil, err
	}
	if p := passwordProblems(*n.password, [][2]string{{"email", n.email}}); len(p) > 0 {
		return 0, nil, weak(p, true)
	}
	uid, _, err := s.openISP(r, n)
	if err != nil {
		return 0, nil, err
	}
	u, err := s.userByID(r, uid)
	if err != nil {
		return 0, nil, err
	}
	out, err := s.issue(r, u, scopeISP)
	return 201, out, err
}

func (s *Server) addISP(r *Request) (int, any, error) {
	var raw map[string]json.RawMessage
	if err := r.decode(&raw); err != nil {
		return 0, nil, err
	}
	n, err := readOpen(raw, true)
	if err != nil {
		return 0, nil, err
	}
	uid, ispID, err := s.openISP(r, n)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	tk := s.MakeInvite(uid, 0, scopeISP)
	row, err := s.ispRowByID(ctx, s.DB, ispID)
	if err != nil {
		return 0, nil, err
	}
	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		return s.queueInviteIn(ctx, tx, n.email, strings.TrimSpace(n.ownerName), scopeISP, tk, row.Name, "the owner", byName(r, "Syltech"))
	}); err != nil {
		return 0, nil, err
	}
	return 201, map[string]any{"isp": row, "token": tk}, nil
}

func (s *Server) reinviteOwner(r *Request) (int, any, error) {
	id, err := pathISP(r)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	var out map[string]any
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		row, err := s.ispRowByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if row.OwnerJoined {
			return Fail(400, "already_joined", "The owner has already joined. They can reset their password from the sign-in page.")
		}
		v, err := bumpVersion(ctx, tx, row.ownerID)
		if err != nil {
			return err
		}
		tk := s.MakeInvite(row.ownerID, v, scopeISP)
		if err := s.queueInviteIn(ctx, tx, row.OwnerEmail, row.ownerName, scopeISP, tk, row.Name, "the owner", byName(r, "Syltech")); err != nil {
			return err
		}
		out = map[string]any{"isp": row, "token": tk}
		return s.auditIn(r, tx, "isp.owner_reinvited", &id, "ISP", id, row.Name, nil)
	})
	return 200, out, err
}

func (s *Server) ispSetup(r *Request) (int, any, error) {
	id, err := pathISP(r)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	row, err := s.ispRowByID(ctx, s.DB, id)
	if err != nil {
		return 0, nil, err
	}
	out, err := s.setupProgress(ctx, id, row.Slug, row.Status, row.OwnerJoined)
	if err != nil {
		return 0, nil, err
	}
	out["isp"] = map[string]any{"id": id, "name": row.Name, "slug": row.Slug, "owner": row.ownerName, "owner_email": row.OwnerEmail,
		"phone": row.Phone, "status": row.Status}
	return 200, out, nil
}

// forgetPublic: the hotspot page and the public map list only active ISPs (sent when the change commits).
func forgetPublic(ctx context.Context, tx pgx.Tx, slug string) error {
	_, err := tx.Exec(ctx, `SELECT pg_notify('syld_forget', $1), pg_notify('syld_forget', 'near'), pg_notify('syld_forget', 'directory')`,
		"portal:"+slug)
	return err
}

func (s *Server) updateISP(r *Request) (int, any, error) {
	id, err := pathISP(r)
	if err != nil {
		return 0, nil, err
	}
	var raw map[string]json.RawMessage
	if err := r.decode(&raw); err != nil {
		return 0, nil, err
	}
	f := map[string]string{}
	var tierID *int64
	if v, ok := raw["tier_id"]; ok && !isNull(v) {
		var n int64
		if json.Unmarshal(v, &n) != nil {
			f["tier_id"] = "Input should be a valid integer"
		} else {
			tierID = &n
		}
	}
	when := func(k string) (*time.Time, bool) {
		v, ok := raw[k]
		if !ok {
			return nil, false
		}
		if isNull(v) {
			return nil, true
		}
		var sv string
		if json.Unmarshal(v, &sv) != nil {
			f[k] = "Input should be a valid datetime"
			return nil, true
		}
		t, e := whenIn(k, sv)
		if e != nil {
			f[k] = e.Message
			return nil, true
		}
		return &t, true
	}
	expires, setExpires := when("tier_expires_at")
	trial, setTrial := when("trial_ends_at")
	var status *string
	if v, ok := raw["status"]; ok && !isNull(v) {
		var sv string
		if json.Unmarshal(v, &sv) != nil || !contains(ispStatuses, sv) {
			f["status"] = "Input should be 'active', 'suspended' or 'expired'"
		} else {
			status = &sv
		}
	}
	paid := false
	if v, ok := raw["paid"]; ok && !isNull(v) {
		if string(v) != "true" {
			f["paid"] = "Input should be True"
		} else {
			paid = true
		}
	}
	if len(f) > 0 {
		return 0, nil, fieldErrors(f, "tier_id", "tier_expires_at", "status", "paid", "trial_ends_at")
	}
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var slug, name, cur string
		var oldTier int64
		var paidAt, trialEnds *time.Time
		err := tx.QueryRow(ctx, `SELECT slug, name, status, tier_id, paid_at, trial_ends_at FROM tenancy_isp WHERE id = $1 FOR UPDATE`, id).
			Scan(&slug, &name, &cur, &oldTier, &paidAt, &trialEnds)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("ISP not found.")
		}
		if err != nil {
			return err
		}
		public := false
		if present(raw, "tier_id") {
			if tierID == nil {
				return notFound("No such plan.")
			}
			var days *int
			if err := tx.QueryRow(ctx, `SELECT trial_days FROM tenancy_tier WHERE id = $1`, *tierID).Scan(&days); errors.Is(err, pgx.ErrNoRows) {
				return notFound("No such plan.")
			} else if err != nil {
				return err
			}
			if expires == nil && days != nil && *days > 0 {
				t := time.Now().AddDate(0, 0, *days)
				expires = &t
			}
			if _, err := tx.Exec(ctx, `UPDATE tenancy_isp SET tier_id = $2, tier_started_at = now(), tier_expires_at = $3,
				status = CASE WHEN status = 'expired' THEN 'active' ELSE status END, updated_at = now() WHERE id = $1`, id, *tierID, expires); err != nil {
				return err
			}
			if cur == "expired" {
				cur, public = "active", true
			}
			if err := s.auditIn(r, tx, "isp.tier_changed", &id, "ISP", id, name, map[string]any{"from": oldTier, "to": *tierID}); err != nil {
				return err
			}
		} else if setExpires {
			if _, err := tx.Exec(ctx, `UPDATE tenancy_isp SET tier_expires_at = $2, updated_at = now() WHERE id = $1`, id, expires); err != nil {
				return err
			}
		}
		locked := func(trial *time.Time) bool { return paidAt == nil && trial != nil && !trial.After(time.Now()) }
		switch {
		case paid && paidAt == nil:
			wasLocked := locked(trialEnds)
			now := time.Now()
			paidAt = &now
			if wasLocked && cur == "expired" {
				cur = "active"
			}
			if _, err := tx.Exec(ctx, `UPDATE tenancy_isp SET paid_at = $2, status = $3, updated_at = now() WHERE id = $1`, id, now, cur); err != nil {
				return err
			}
			if err := s.auditIn(r, tx, "isp.marked_paid", &id, "ISP", id, name,
				map[string]any{"reason": "marked paid by Syltech staff", "unlocked": wasLocked}); err != nil {
				return err
			}
			public = public || wasLocked
		case paid:
		case setTrial:
			if !locked(trial) && cur == "expired" && paidAt == nil {
				cur = "active"
			}
			if _, err := tx.Exec(ctx, `UPDATE tenancy_isp SET trial_ends_at = $2, status = $3, updated_at = now() WHERE id = $1`, id, trial, cur); err != nil {
				return err
			}
			iso := func(t *time.Time) any {
				if t == nil {
					return nil
				}
				return pyISO(*t)
			}
			if err := s.auditIn(r, tx, "isp.trial_changed", &id, "ISP", id, name, map[string]any{"from": iso(trialEnds), "to": iso(trial)}); err != nil {
				return err
			}
			public = true
		}
		if status != nil && *status != cur {
			if _, err := tx.Exec(ctx, `UPDATE tenancy_isp SET status = $2, updated_at = now() WHERE id = $1`, id, *status); err != nil {
				return err
			}
			if err := s.auditIn(r, tx, "isp.status_changed", &id, "ISP", id, name, map[string]any{"status": *status}); err != nil {
				return err
			}
			public = true // a suspended ISP leaves the map and its hotspot page at once
		}
		if public {
			return forgetPublic(ctx, tx, slug)
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	row, err := s.ispRowByID(ctx, s.DB, id)
	return 200, row, err
}

// handOver: Syltech leaves the remaining setup steps to the ISP: a request from Syltech (waiting for the ISP)
// listing what's left, an alert on their dashboard and an email to the owner, all in one transaction.
func (s *Server) handOver(r *Request) (int, any, error) {
	id, err := pathISP(r)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Message *string `json:"message"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	msg := ""
	if in.Message != nil {
		if len([]rune(*in.Message)) > 2000 {
			return 0, nil, invalid("message", "String should have at most 2000 characters")
		}
		msg = strings.TrimSpace(*in.Message)
	}
	ctx := r.Context()
	row, err := s.ispRowByID(ctx, s.DB, id)
	if err != nil {
		return 0, nil, err
	}
	progress, err := s.setupProgress(ctx, id, row.Slug, row.Status, row.OwnerJoined)
	if err != nil {
		return 0, nil, err
	}
	var left, done []string
	var todo []string
	for _, st := range progress["stages"].([]map[string]any) {
		if st["done"].(bool) {
			done = append(done, st["title"].(string))
			continue
		}
		left = append(left, st["key"].(string))
		var labels []string
		for _, c := range st["checks"].([]check) {
			if !c.Done {
				labels = append(labels, c.Label)
			}
		}
		todo = append(todo, st["title"].(string)+": "+strings.Join(labels, "; "))
	}
	title := "Your Syltech setup is ready"
	if len(left) > 0 {
		title = "Finish setting up: " + strconv.Itoa(len(left)) + " step"
		if len(left) != 1 {
			title += "s"
		}
		title += " left"
	}
	var lines []string
	if msg != "" {
		lines = append(lines, msg)
	}
	if len(done) > 0 {
		lines = append(lines, "Done for you: "+strings.Join(done, ", "))
	}
	if len(todo) > 0 {
		lines = append(lines, "Still to do:")
		for _, t := range todo {
			lines = append(lines, "- "+t)
		}
	}
	body := strings.Join(lines, "\n")
	if left == nil {
		left = []string{}
	}
	if done == nil {
		done = []string{}
	}
	var ticket int64
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO support_platformticket (title, description, category, priority, status, team, context,
			created_at, updated_at, isp_id, opened_by_id, assignee_id)
			VALUES ($1, $2, 'account', 'normal', 'waiting', 'support', $3, now(), now(), $4, $5, $5) RETURNING id`,
			messages.Cut(title, 140), messages.Cut(body, 4000), map[string]any{"setup_handover": map[string]any{"left": left, "done": done}},
			id, r.User.ID).Scan(&ticket); err != nil {
			return err
		}
		link := "/tickets/syltech?t=" + strconv.FormatInt(ticket, 10)
		alert := msg
		if alert == "" {
			alert = "Open it to see what's left."
		}
		if err := messages.Notify(ctx, tx, s.Cfg.SiteURL, messages.Notification{ISP: id, Kind: "support_reply", Link: link, Title: title,
			Body: messages.Cut(alert, 280)}); err != nil {
			return err
		}
		var ownerActive bool
		if err := tx.QueryRow(ctx, `SELECT is_active FROM accounts_user WHERE id = $1`, row.ownerID).Scan(&ownerActive); err != nil {
			return err
		}
		if ownerActive {
			var mailLines []string
			for _, l := range lines {
				if l != "" {
					mailLines = append(mailLines, l)
				}
			}
			if _, err := messages.QueueEmail(ctx, tx, messages.Email{To: row.OwnerEmail, Kind: "support_reply", ISP: &id,
				Subject: "Syltech: " + title, Title: title, Lines: mailLines, Dedupe: "handover:" + strconv.FormatInt(ticket, 10),
				Button: &[2]string{"Continue your setup", strings.TrimRight(s.Cfg.SiteURL, "/") + link}}); err != nil {
				return err
			}
		}
		return s.auditIn(r, tx, "isp.setup_handed_over", &id, "ISP", id, row.Name, map[string]any{"ticket": ticket})
	})
	if err != nil {
		return 0, nil, err
	}
	return 200, map[string]int64{"ticket_id": ticket}, nil
}

// ---- paid add-on prices ---------------------------------------------------------------------------------------

func (s *Server) addonPricing(r *Request) (int, any, error) {
	fee := "0.00"
	if err := s.DB.QueryRow(r.Context(), `SELECT staff_monthly_fee::text FROM billing_addonpricing WHERE id = 1`).Scan(&fee); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, err
	}
	return 200, map[string]string{"staff_monthly_fee": fee}, nil
}

func (s *Server) putAddonPricing(r *Request) (int, any, error) {
	var raw map[string]json.RawMessage
	if err := r.decode(&raw); err != nil {
		return 0, nil, err
	}
	v, ok := raw["staff_monthly_fee"]
	if !ok {
		return 0, nil, invalid("staff_monthly_fee", "Field required")
	}
	c, e := decimalIn("staff_monthly_fee", v, 99, 2, 100000)
	if e != nil {
		return 0, nil, e
	}
	if c == nil {
		return 0, nil, invalid("staff_monthly_fee", "Decimal input should be an integer, float, string or Decimal object")
	}
	ctx := r.Context()
	var fee string
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO billing_addonpricing (id, staff_monthly_fee, currency, updated_at)
			VALUES (1, 0, 'KES', now()) ON CONFLICT (id) DO NOTHING`); err != nil {
			return err
		}
		var old string
		if err := tx.QueryRow(ctx, `SELECT staff_monthly_fee::text FROM billing_addonpricing WHERE id = 1 FOR UPDATE`).Scan(&old); err != nil {
			return err
		}
		fee = old
		if cur, _ := billing.Cents(old); cur == *c {
			return nil
		}
		fee = billing.Numeric(*c)
		if _, err := tx.Exec(ctx, `UPDATE billing_addonpricing SET staff_monthly_fee = $1::numeric, updated_at = now() WHERE id = 1`, fee); err != nil {
			return err
		}
		return s.auditIn(r, tx, "platform.addon_pricing", nil, "", "", "", map[string]any{"staff_monthly_fee": map[string]string{"from": old, "to": fee}})
	})
	return 200, map[string]string{"staff_monthly_fee": fee}, err
}
