package api

// Service availability for an ISP's routers (apps/routers/analytics_api.py), built from the outage log. Each answer
// is one grouped query plus a bounded list of outages, cached a minute and dropped as soon as an outage opens or
// closes (Forget("avail"), sent by whoever opens or closes one).

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"syltech/internal/messages"
	"syltech/internal/routers"
)

var (
	availVersion atomic.Int64
	availCache   = newCache[any](512)
	levels       = map[string]int{"low": 0, "high": 1, "critical": 2}
)

func (s *Server) availabilityRoutes() {
	s.handle("GET /analytics/availability", ispAuth, s.availability)
	s.handle("GET /analytics/incidents", ispAuth, s.incidentLog)
	s.handle("GET /analytics/down-now", ispAuth, s.downNow)
}

// period: a few fixed periods keep the cache small.
func period(days int) int {
	best := 7
	for _, p := range []int{30, 90} {
		if abs(p-days) < abs(best-days) {
			best = p
		}
	}
	return best
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// pct is the share of the watched time a router was up, to 3 decimals; nil when it wasn't watched at all.
func pct(down, watched float64) *float64 {
	if watched <= 0 {
		return nil
	}
	v := math.Round(math.Max(0, 100*(1-down/watched))*1000) / 1000
	return &v
}

// monitored: how much of the window the router was watched (it can't be down before it was first online).
func monitored(firstOnline *time.Time, start, end time.Time) float64 {
	begin := end
	if firstOnline != nil {
		begin = start
		if firstOnline.After(start) {
			begin = *firstOnline
		}
	}
	return math.Max(end.Sub(begin).Seconds(), 0)
}

type downtime struct {
	down, longest float64 // seconds
	outages       int
}

// downtimeByRouter: each router's downtime in [start, end], every outage clipped to the window. One grouped query.
func (s *Server) downtimeByRouter(ctx context.Context, isp string, start, end time.Time, router *string) (map[string]downtime, error) {
	rows, err := s.DB.Query(ctx, `SELECT router_id::text,
			EXTRACT(EPOCH FROM sum(LEAST(COALESCE(ended_at, $3), $3) - GREATEST(started_at, $2)))::float8, count(*),
			EXTRACT(EPOCH FROM max(LEAST(COALESCE(ended_at, $3), $3) - GREATEST(started_at, $2)))::float8
		FROM routers_routerincident WHERE isp_id = $1 AND started_at < $3 AND (ended_at IS NULL OR ended_at > $2)
			AND ($4::uuid IS NULL OR router_id = $4)
		GROUP BY router_id`, isp, start, end, router)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]downtime{}
	for rows.Next() {
		var id string
		var d downtime
		if err := rows.Scan(&id, &d.down, &d.outages, &d.longest); err != nil {
			return nil, err
		}
		out[id] = d
	}
	return out, rows.Err()
}

type span struct {
	start time.Time
	end   *time.Time
}

func (s *Server) spans(ctx context.Context, isp string, router *string, start, end time.Time, limit int) ([]span, error) {
	rows, err := s.DB.Query(ctx, `SELECT i.started_at, i.ended_at FROM routers_routerincident i JOIN routers_router r ON r.id = i.router_id
		WHERE i.isp_id = $1 AND ($2::uuid IS NULL OR i.router_id = $2) AND ($2::uuid IS NOT NULL OR r.enabled)
			AND i.started_at < $4 AND (i.ended_at IS NULL OR i.ended_at > $3) LIMIT $5`, isp, router, start, end, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (span, error) {
		var x span
		return x, row.Scan(&x.start, &x.end)
	})
}

// daily: downtime per local (Nairobi) day across [start, end].
func daily(spans []span, start, end time.Time) []map[string]any {
	tz := messages.Nairobi
	type day struct {
		key string
		s   int
	}
	var days []*day
	index := map[string]*day{}
	first := start.In(tz)
	d := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, tz)
	last := end.In(tz).Format(time.DateOnly)
	for {
		k := d.Format(time.DateOnly)
		x := &day{key: k}
		days = append(days, x)
		index[k] = x
		if k >= last {
			break
		}
		d = d.AddDate(0, 0, 1)
	}
	for _, sp := range spans {
		a, b := sp.start, end
		if sp.end != nil && sp.end.Before(end) {
			b = *sp.end
		}
		if a.Before(start) {
			a = start
		}
		for a.Before(b) {
			local := a.In(tz)
			midnight := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, tz)
			chunk := b
			if midnight.Before(b) {
				chunk = midnight
			}
			if x := index[local.Format(time.DateOnly)]; x != nil {
				x.s += int(chunk.Sub(a).Seconds())
			}
			a = chunk
		}
	}
	out := make([]map[string]any, len(days))
	for i, x := range days {
		out[i] = map[string]any{"date": x.key, "down_s": x.s}
	}
	return out
}

// byHour: when outages start, by local hour of day (shows patterns like evening power cuts).
func byHour(spans []span) []int {
	hours := make([]int, 24)
	for _, sp := range spans {
		hours[sp.start.In(messages.Nairobi).Hour()]++
	}
	return hours
}

func (s *Server) reliability(ctx context.Context, isp string, o *routerOut, days int) (any, error) {
	now := time.Now()
	start := now.Add(-time.Duration(days) * 24 * time.Hour)
	d, err := s.downtimeByRouter(ctx, isp, start, now, &o.ID)
	if err != nil {
		return nil, err
	}
	x := d[o.ID]
	var first *time.Time
	if o.FirstOnline != nil {
		t := time.Time(*o.FirstOnline)
		first = &t
	}
	sp, err := s.spans(ctx, isp, &o.ID, start, now, 2000)
	if err != nil {
		return nil, err
	}
	mttr := 0
	if x.outages > 0 {
		mttr = int(x.down) / x.outages
	}
	return map[string]any{"days": days, "availability": pct(x.down, monitored(first, start, now)), "outages": x.outages,
		"down_s": int(x.down), "longest_s": int(x.longest), "mttr_s": mttr, "daily": daily(sp, start, now), "hours": byHour(sp)}, nil
}

type availRow struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Site     string   `json:"site"`
	Model    string   `json:"model"`
	Status   string   `json:"status"`
	Outages  int      `json:"outages"`
	Down     int      `json:"down_s"`
	Longest  int      `json:"longest_s"`
	Watched  int      `json:"watched_s"`
	Avail    *float64 `json:"availability"`
	position int
}

func stats(rows []*availRow) map[string]any {
	down, watched, outages := 0, 0, 0
	for _, r := range rows {
		down, watched, outages = down+r.Down, watched+r.Watched, outages+r.Outages
	}
	mttr := 0
	if outages > 0 {
		mttr = down / outages
	}
	return map[string]any{"routers": len(rows), "outages": outages, "down_s": down,
		"availability": pct(float64(down), float64(watched)), "mttr_s": mttr}
}

// worstFirst: no availability last, then lowest first; ties keep their order.
func worstFirst(a *float64) (bool, float64) {
	if a == nil {
		return true, 0
	}
	return false, *a
}

func less(a, b *float64) bool {
	na, va := worstFirst(a)
	nb, vb := worstFirst(b)
	if na != nb {
		return !na
	}
	return va < vb
}

func (s *Server) availability(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	days, err := r.queryInt("days", 30, 1, 90)
	if err != nil {
		return 0, nil, err
	}
	days = period(days)
	key := fmt.Sprintf("a:%d:%s:%d", availVersion.Load(), t.ISP.ID, days)
	if v, ok := availCache.get(key); ok {
		return 200, v, nil
	}
	ctx := r.Context()
	now := time.Now()
	start := now.Add(-time.Duration(days) * 24 * time.Hour)
	rows, err := s.DB.Query(ctx, `SELECT id::text, name, site, board_name, status, first_online_at FROM routers_router
		WHERE isp_id = $1 AND enabled ORDER BY name`, t.ISP.ID)
	if err != nil {
		return 0, nil, err
	}
	var list []*availRow
	firsts := map[string]*time.Time{}
	for rows.Next() {
		x := &availRow{}
		var first *time.Time
		if err := rows.Scan(&x.ID, &x.Name, &x.Site, &x.Model, &x.Status, &first); err != nil {
			rows.Close()
			return 0, nil, err
		}
		if x.Site == "" {
			x.Site = "No site"
		}
		if x.Model == "" {
			x.Model = "Unknown"
		}
		x.position = len(list)
		firsts[x.ID] = first
		list = append(list, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	down, err := s.downtimeByRouter(ctx, t.ISP.ID, start, now, nil)
	if err != nil {
		return 0, nil, err
	}
	for _, x := range list {
		d := down[x.ID]
		watched := monitored(firsts[x.ID], start, now)
		x.Outages, x.Down, x.Longest, x.Watched = d.outages, int(d.down), int(d.longest), int(watched)
		x.Avail = pct(d.down, watched)
	}
	sort.SliceStable(list, func(i, j int) bool { return less(list[i].Avail, list[j].Avail) })
	group := func(by func(*availRow) string) []map[string]any {
		var order []string
		parts := map[string][]*availRow{}
		for _, x := range list {
			k := by(x)
			if _, ok := parts[k]; !ok {
				order = append(order, k)
			}
			parts[k] = append(parts[k], x)
		}
		out := make([]map[string]any, 0, len(order))
		for _, k := range order {
			g := stats(parts[k])
			g["name"] = k
			out = append(out, g)
		}
		sort.SliceStable(out, func(i, j int) bool { return less(out[i]["availability"].(*float64), out[j]["availability"].(*float64)) })
		return out
	}
	sp, err := s.spans(ctx, t.ISP.ID, nil, start, now, 5000)
	if err != nil {
		return 0, nil, err
	}
	if list == nil {
		list = []*availRow{}
	}
	v := map[string]any{"days": days, "summary": stats(list), "routers": list,
		"by_site": group(func(x *availRow) string { return x.Site }), "by_model": group(func(x *availRow) string { return x.Model }),
		"daily": daily(sp, start, now), "hours": byHour(sp)}
	availCache.set(key, v, time.Minute)
	return 200, v, nil
}

type incidentOut struct {
	ID       int64  `json:"id"`
	RouterID string `json:"router_id"`
	Router   string `json:"router"`
	Site     string `json:"site"`
	Started  Time   `json:"started_at"`
	Ended    *Time  `json:"ended_at"`
	Duration int    `json:"duration_s"`
	Cause    string `json:"cause"`
	Affected int    `json:"customers"`
	Severity string `json:"severity"`
	started  time.Time
}

const incidentCols = `i.id, i.router_id::text, r.name, r.site, i.started_at, i.ended_at, i.cause, i.customers, i.severity`

func scanIncident(row pgx.CollectableRow, now time.Time) (incidentOut, error) {
	var x incidentOut
	var ended *time.Time
	err := row.Scan(&x.ID, &x.RouterID, &x.Router, &x.Site, &x.started, &ended, &x.Cause, &x.Affected, &x.Severity)
	x.Started, x.Ended = Time(x.started), timePtr(ended)
	end := now
	if ended != nil {
		end = *ended
	} else if l := routers.Severity(now.Sub(x.started), x.Affected); levels[l] > levels[x.Severity] {
		x.Severity = l // an open outage shows how bad it is now
	}
	x.Duration = int(end.Sub(x.started).Seconds())
	return x, err
}

// cursor is the keyset position of an outage, written as the API always has: "<epoch seconds>_<id>".
func cursor(at time.Time, id int64) string {
	ts := strconv.FormatFloat(float64(at.UnixMicro())/1e6, 'f', -1, 64)
	if !strings.Contains(ts, ".") {
		ts += ".0"
	}
	return ts + "_" + strconv.FormatInt(id, 10)
}

// incidentLog: the downtime log, newest first; keyset pages, or numbered pages with a total for the table.
func (s *Server) incidentLog(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	state, err := r.queryChoice("state", "all", roles{"open": true, "closed": true, "all": true})
	if err != nil {
		return 0, nil, err
	}
	severity, err := r.queryChoice("severity", "", roles{"low": true, "high": true, "critical": true})
	if err != nil {
		return 0, nil, err
	}
	var router *string
	if v := r.URL.Query().Get("router_id"); v != "" {
		if !isUUID(v) {
			return 0, nil, invalid("router_id", "Input should be a valid UUID")
		}
		router = &v
	}
	limit, err := r.queryInt("limit", 25, 1, 100)
	if err != nil {
		return 0, nil, err
	}
	page, err := r.queryInt("page", 0, 1, 10000)
	if err != nil {
		return 0, nil, err
	}
	before := r.URL.Query().Get("before")
	if err := checkText("before", &before, false, 0, 64); err != nil {
		return 0, nil, err
	}
	var at *time.Time
	var lastID *int64
	if i := strings.LastIndexByte(before, '_'); i >= 0 {
		ts, id := before[:i], before[i+1:]
		f, err1 := strconv.ParseFloat(ts, 64)
		n, err2 := strconv.ParseInt(id, 10, 64)
		if err1 == nil && err2 == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
			tm := time.UnixMicro(int64(math.Round(f * 1e6)))
			at, lastID = &tm, &n
		}
	}
	const where = ` FROM routers_routerincident i JOIN routers_router r ON r.id = i.router_id WHERE i.isp_id = $1
		AND CASE $2 WHEN 'open' THEN i.ended_at IS NULL AND r.enabled WHEN 'closed' THEN i.ended_at IS NOT NULL ELSE true END
		AND ($3::uuid IS NULL OR i.router_id = $3) AND ($4 = '' OR i.severity = $4)`
	ctx := r.Context()
	now := time.Now()
	collect := func(rows pgx.Rows) ([]incidentOut, error) {
		items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (incidentOut, error) { return scanIncident(row, now) })
		if items == nil {
			items = []incidentOut{}
		}
		return items, err
	}
	if page > 0 {
		var total int
		if err := s.DB.QueryRow(ctx, `SELECT count(*)`+where, t.ISP.ID, state, router, severity).Scan(&total); err != nil {
			return 0, nil, err
		}
		rows, err := s.DB.Query(ctx, `SELECT `+incidentCols+where+` ORDER BY i.started_at DESC, i.id DESC LIMIT $5 OFFSET $6`,
			t.ISP.ID, state, router, severity, limit, (page-1)*limit)
		if err != nil {
			return 0, nil, err
		}
		items, err := collect(rows)
		return 200, map[string]any{"items": items, "next": nil, "total": total, "page": page}, err
	}
	rows, err := s.DB.Query(ctx, `SELECT `+incidentCols+where+`
		AND ($5::timestamptz IS NULL OR (i.started_at, i.id) < ($5, $6)) ORDER BY i.started_at DESC, i.id DESC LIMIT $7`,
		t.ISP.ID, state, router, severity, at, lastID, limit+1)
	if err != nil {
		return 0, nil, err
	}
	items, err := collect(rows)
	if err != nil {
		return 0, nil, err
	}
	var next *string
	if len(items) > limit {
		last := items[limit-1]
		c := cursor(last.started, last.ID)
		next, items = &c, items[:limit]
	}
	return 200, map[string]any{"items": items, "next": next, "total": nil, "page": nil}, nil
}

// downNow: routers down right now, most urgent first, for the top of the dashboard.
func (s *Server) downNow(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	now := time.Now()
	rows, err := s.DB.Query(r.Context(), `SELECT `+incidentCols+` FROM routers_routerincident i JOIN routers_router r ON r.id = i.router_id
		WHERE i.isp_id = $1 AND i.ended_at IS NULL AND r.enabled ORDER BY i.started_at LIMIT 50`, t.ISP.ID)
	if err != nil {
		return 0, nil, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (incidentOut, error) { return scanIncident(row, now) })
	if err != nil {
		return 0, nil, err
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if levels[a.Severity] != levels[b.Severity] {
			return levels[a.Severity] > levels[b.Severity]
		}
		if a.Affected != b.Affected {
			return a.Affected > b.Affected
		}
		return a.started.Before(b.started)
	})
	if items == nil {
		items = []incidentOut{}
	}
	return 200, items, nil
}
