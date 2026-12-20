package api

// Analytics → Payments and Customers (apps/subscribers/analytics_api.py). Each page is a handful of grouped
// queries over (isp, time) indexes; Postgres does the counting and the sums, Go only shapes the answer. A page is
// kept for a minute per ISP and period: these are glanced at, not used to reconcile.

import (
	"context"
	"math"
	"strconv"
	"time"

	"syltech/internal/messages"
	"syltech/internal/payments"
)

var analyticsCache = newCache[map[string]any](2000)

const analyticsFor = time.Minute

func (s *Server) analyticsRoutes() {
	s.handle("GET /analytics/payments", ispAuth, s.paymentsAnalytics)
	s.handle("GET /analytics/customers", ispAuth, s.customersAnalytics)
}

// dayList is every Nairobi date from start to end, as "2006-01-02".
func dayList(start, end time.Time) []string {
	d := start.In(messages.Nairobi)
	d = time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, messages.Nairobi)
	last := end.In(messages.Nairobi).Format(time.DateOnly)
	var out []string
	for {
		k := d.Format(time.DateOnly)
		out = append(out, k)
		if k >= last {
			return out
		}
		d = d.AddDate(0, 0, 1)
	}
}

func rate(part, whole int) any {
	if whole == 0 {
		return nil
	}
	return math.Round(1000*float64(part)/float64(whole)) / 10
}

func (s *Server) analyticsPage(r *Request, name string, build func(ctx context.Context, isp string, days int) (map[string]any, error)) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	n, err := r.queryInt("days", 30, 1, 90)
	if err != nil {
		return 0, nil, err
	}
	days := period(n)
	key := name + ":" + t.ISP.ID + ":" + strconv.Itoa(days)
	if out, ok := analyticsCache.get(key); ok {
		return 200, out, nil
	}
	out, err := build(r.Context(), t.ISP.ID, days)
	if err != nil {
		return 0, nil, err
	}
	analyticsCache.set(key, out, analyticsFor)
	return 200, out, nil
}

// ---- payments ---------------------------------------------------------------------------------------------------

func (s *Server) paymentsAnalytics(r *Request) (int, any, error) {
	return s.analyticsPage(r, "pay", s.paymentsFor)
}

func (s *Server) paymentsFor(ctx context.Context, isp string, days int) (map[string]any, error) {
	now := time.Now().UTC()
	start := now.Add(-time.Duration(days) * 24 * time.Hour)

	// sales: subscription_isp_start_idx
	const subs = ` FROM subscribers_subscription x WHERE x.isp_id = $1 AND x.starts_at >= $2 AND x.starts_at <= $3`
	var total, mpesa, vouchers, manual, hotspot, pppoe string
	var sales int
	if err := s.DB.QueryRow(ctx, `SELECT coalesce(sum(x.price), 0)::numeric(14,2)::text, count(*),
		coalesce(sum(x.price) FILTER (WHERE x.source = 'payment'), 0)::numeric(14,2)::text,
		coalesce(sum(x.price) FILTER (WHERE x.source = 'voucher'), 0)::numeric(14,2)::text,
		coalesce(sum(x.price) FILTER (WHERE x.source = 'manual'), 0)::numeric(14,2)::text,
		coalesce(sum(x.price) FILTER (WHERE s.kind = 'hotspot'), 0)::numeric(14,2)::text,
		coalesce(sum(x.price) FILTER (WHERE s.kind = 'pppoe'), 0)::numeric(14,2)::text
		FROM subscribers_subscription x JOIN subscribers_subscriber s ON s.id = x.subscriber_id
		WHERE x.isp_id = $1 AND x.starts_at >= $2 AND x.starts_at <= $3`, isp, start, now).
		Scan(&total, &sales, &mpesa, &vouchers, &manual, &hotspot, &pppoe); err != nil {
		return nil, err
	}
	type day struct {
		revenue      string
		sales        int
		paid, failed int
	}
	byDay := map[string]*day{}
	at := func(k string) *day {
		if byDay[k] == nil {
			byDay[k] = &day{revenue: "0.00"}
		}
		return byDay[k]
	}
	rows, err := s.DB.Query(ctx, `SELECT to_char(x.starts_at AT TIME ZONE 'Africa/Nairobi', 'YYYY-MM-DD') d,
		sum(x.price)::numeric(14,2)::text, count(*)`+subs+` GROUP BY d`, isp, start, now)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k, rev string
		var n int
		if err := rows.Scan(&k, &rev, &n); err != nil {
			rows.Close()
			return nil, err
		}
		at(k).revenue, at(k).sales = rev, n
	}
	rows.Close()
	packages := []map[string]any{}
	rows, err = s.DB.Query(ctx, `SELECT x.package_name, sum(x.price)::numeric(14,2)::text t, count(*)`+subs+`
		GROUP BY x.package_name ORDER BY sum(x.price) DESC, x.package_name LIMIT 8`, isp, start, now)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var name, rev string
		var n int
		if err := rows.Scan(&name, &rev, &n); err != nil {
			rows.Close()
			return nil, err
		}
		packages = append(packages, map[string]any{"name": name, "revenue": rev, "sales": n})
	}
	rows.Close()

	// M-Pesa prompts for customers: mpesatx_isp_created_idx
	const tx = ` FROM payments_mpesatransaction m WHERE m.isp_id = $1 AND m.purpose = 'subscriber'
		AND m.created_at >= $2 AND m.created_at <= $3`
	var attempts, paid, failed, pending, undelivered int
	var collected string
	var average *string
	if err := s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE m.status = 'paid'),
		count(*) FILTER (WHERE m.status = 'failed'), count(*) FILTER (WHERE m.status IN ('queued', 'prompted')),
		count(*) FILTER (WHERE m.status = 'paid' AND m.fulfilled_at IS NULL),
		coalesce(sum(m.amount) FILTER (WHERE m.status = 'paid'), 0)::numeric(14,2)::text,
		(round(sum(m.amount) FILTER (WHERE m.status = 'paid') / nullif(count(*) FILTER (WHERE m.status = 'paid'), 0), 2))::text`+tx,
		isp, start, now).Scan(&attempts, &paid, &failed, &pending, &undelivered, &collected, &average); err != nil {
		return nil, err
	}
	rows, err = s.DB.Query(ctx, `SELECT to_char(m.created_at AT TIME ZONE 'Africa/Nairobi', 'YYYY-MM-DD') d,
		count(*) FILTER (WHERE m.status = 'paid'), count(*) FILTER (WHERE m.status = 'failed')`+tx+` GROUP BY d`, isp, start, now)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k string
		var p, f int
		if err := rows.Scan(&k, &p, &f); err != nil {
			rows.Close()
			return nil, err
		}
		at(k).paid, at(k).failed = p, f
	}
	rows.Close()
	failures := []map[string]any{}
	rows, err = s.DB.Query(ctx, `SELECT m.result_code, count(*) n`+tx+` AND m.status = 'failed'
		GROUP BY m.result_code ORDER BY n DESC, m.result_code LIMIT 8`, isp, start, now)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var code string
		var n int
		if err := rows.Scan(&code, &n); err != nil {
			rows.Close()
			return nil, err
		}
		reason := payments.ResultText(code, "Other")
		if code == "timeout" || code == "1037" {
			reason = "No answer from the phone"
		}
		shown := code
		if shown == "" {
			shown = "?"
		}
		failures = append(failures, map[string]any{"code": shown, "n": n, "reason": reason})
	}
	rows.Close()
	gateways := []map[string]any{}
	rows, err = s.DB.Query(ctx, `SELECT m.gateway, count(*) a, count(*) FILTER (WHERE m.status = 'paid')`+tx+`
		GROUP BY m.gateway ORDER BY a DESC, m.gateway`, isp, start, now)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var g string
		var a, p int
		if err := rows.Scan(&g, &a, &p); err != nil {
			rows.Close()
			return nil, err
		}
		gateways = append(gateways, map[string]any{"gateway": g, "attempts": a, "paid": p})
	}
	rows.Close()

	daily := []map[string]any{}
	for _, k := range dayList(start, now) {
		d := at(k)
		daily = append(daily, map[string]any{"date": k, "revenue": d.revenue, "sales": d.sales, "paid": d.paid, "failed": d.failed})
	}
	var avg any
	if average != nil {
		avg = *average
	}
	return map[string]any{
		"days": days,
		"revenue": map[string]any{"total": total, "mpesa": mpesa, "vouchers": vouchers, "manual": manual,
			"hotspot": hotspot, "pppoe": pppoe, "sales": sales},
		"payments": map[string]any{"attempts": attempts, "paid": paid, "failed": failed, "pending": pending,
			"undelivered": undelivered, "collected": collected, "success_rate": rate(paid, paid+failed), "average": avg},
		"daily": daily, "packages": packages, "failures": failures, "gateways": gateways,
	}, nil
}

// ---- customers --------------------------------------------------------------------------------------------------

func (s *Server) customersAnalytics(r *Request) (int, any, error) {
	return s.analyticsPage(r, "cust", s.customersFor)
}

func (s *Server) customersFor(ctx context.Context, isp string, days int) (map[string]any, error) {
	now := time.Now().UTC()
	start := now.Add(-time.Duration(days) * 24 * time.Hour)
	names := []string{"total", "active", "active_pppoe", "active_hotspot", "expiring_24h", "expiring_3d", "lapsed_7d",
		"never", "disabled", "new"}
	vals := make([]int, len(names))
	ptrs := make([]any, len(names))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	// Expiring counts home (PPPoE) customers only, like the Customers list: hotspot packages are hours long.
	if err := s.DB.QueryRow(ctx, `SELECT count(*),
		count(*) FILTER (WHERE NOT is_disabled AND expires_at > $2),
		count(*) FILTER (WHERE NOT is_disabled AND expires_at > $2 AND kind = 'pppoe'),
		count(*) FILTER (WHERE NOT is_disabled AND expires_at > $2 AND kind = 'hotspot'),
		count(*) FILTER (WHERE NOT is_disabled AND kind = 'pppoe' AND expires_at > $2 AND expires_at <= $2 + interval '24 hours'),
		count(*) FILTER (WHERE NOT is_disabled AND kind = 'pppoe' AND expires_at > $2 AND expires_at <= $2 + interval '3 days'),
		count(*) FILTER (WHERE NOT is_disabled AND expires_at <= $2 AND expires_at > $2 - interval '7 days'),
		count(*) FILTER (WHERE NOT is_disabled AND expires_at IS NULL),
		count(*) FILTER (WHERE is_disabled),
		count(*) FILTER (WHERE created_at >= $3)
		FROM subscribers_subscriber WHERE isp_id = $1`, isp, now, start).Scan(ptrs...); err != nil {
		return nil, err
	}
	counts := map[string]any{}
	for i, n := range names {
		counts[n] = vals[i]
	}

	type area struct {
		name           string
		pppoe, hotspot int
	}
	var areas []*area
	seen := map[string]*area{}
	rows, err := s.DB.Query(ctx, `SELECT s.kind, coalesce(r.site, ''), count(*) n FROM subscribers_subscriber s
		LEFT JOIN routers_router r ON r.id = s.router_id WHERE s.isp_id = $1 AND NOT s.is_disabled AND s.expires_at > $2
		GROUP BY s.kind, r.site ORDER BY n DESC, r.site LIMIT 30`, isp, now)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var kind, site string
		var n int
		if err := rows.Scan(&kind, &site, &n); err != nil {
			rows.Close()
			return nil, err
		}
		name := site
		if name == "" {
			name = "No router set"
			if kind == "hotspot" {
				name = "Hotspot, any router"
			}
		}
		a := seen[name]
		if a == nil {
			a = &area{name: name}
			seen[name] = a
			areas = append(areas, a)
		}
		if kind == "hotspot" {
			a.hotspot += n
		} else {
			a.pppoe += n
		}
	}
	rows.Close()
	// stable, like Python's sorted(): ties keep the order Postgres gave
	for i := 1; i < len(areas); i++ {
		for j := i; j > 0 && areas[j].pppoe+areas[j].hotspot > areas[j-1].pppoe+areas[j-1].hotspot; j-- {
			areas[j], areas[j-1] = areas[j-1], areas[j]
		}
	}
	byArea := []map[string]any{}
	for i, a := range areas {
		if i == 12 {
			break
		}
		byArea = append(byArea, map[string]any{"name": a.name, "pppoe": a.pppoe, "hotspot": a.hotspot})
	}

	packages := []map[string]any{}
	rows, err = s.DB.Query(ctx, `SELECT coalesce(p.name, 'No package'), count(*) n FROM subscribers_subscriber s
		LEFT JOIN packages_package p ON p.id = s.package_id WHERE s.isp_id = $1 AND NOT s.is_disabled AND s.expires_at > $2
		GROUP BY p.name ORDER BY n DESC, p.name LIMIT 8`, isp, now)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			rows.Close()
			return nil, err
		}
		packages = append(packages, map[string]any{"name": name, "n": n})
	}
	rows.Close()

	newDay := map[string]int{}
	rows, err = s.DB.Query(ctx, `SELECT to_char(created_at AT TIME ZONE 'Africa/Nairobi', 'YYYY-MM-DD') d, count(*)
		FROM subscribers_subscriber WHERE isp_id = $1 AND created_at >= $2 GROUP BY d`, isp, start)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			rows.Close()
			return nil, err
		}
		newDay[k] = n
	}
	rows.Close()
	newDaily := []map[string]any{}
	for _, k := range dayList(start, now) {
		newDaily = append(newDaily, map[string]any{"date": k, "n": newDay[k]})
	}

	var buyers, repeat int
	if err := s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE n >= 2) FROM (SELECT count(*) n
		FROM subscribers_subscription WHERE isp_id = $1 AND starts_at >= $2 GROUP BY subscriber_id) b`, isp, start).
		Scan(&buyers, &repeat); err != nil {
		return nil, err
	}
	return map[string]any{
		"days": days, "counts": counts, "by_area": byArea, "packages": packages, "new_daily": newDaily,
		"buyers": buyers, "repeat_buyers": repeat, "repeat_rate": rate(repeat, buyers),
	}, nil
}
