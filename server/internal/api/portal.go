package api

// The hotspot portal (apps/subscribers/portal_api.py): the public page a customer sees when they join an ISP's
// Wi-Fi, and the public site's "internet near you". They pick a package and pay by M-Pesa (or type a voucher);
// their device is registered as a hotspot customer with a login code, the package starts on payment, and the
// portal signs the device in on the router with that code. Later they sign in with the code or the M-Pesa receipt.
//
// The busiest public pages, so: answers are ready-made JSON bytes in memory, dropped the moment something they
// show changes (Postgres tells syld: see listen.go), every write is rate limited per address, phone or device,
// and a payment is polled with its own token instead of a session.

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"syltech/internal/billing"
	"syltech/internal/messages"
	"syltech/internal/payments"
)

const (
	portalTTL = 60 * time.Second // also dropped when packages or payment settings change
	nearKM    = 30.0             // an ISP is listed only if the visitor is within one of its sites' reach
)

var (
	portalPages = newCache[[]byte](5000)
	nearPages   = newCache[[]byte](20000)
	nearVersion atomic.Int64 // bumped when any router's pin, reach or payments change: older answers are unused
	directory   = newCache[[2]bool](1)
)

// json bytes sent as they are
type rawJSON []byte

func (b rawJSON) MarshalJSON() ([]byte, error) { return b, nil }

// ---- who may be listed ---------------------------------------------------------------------------------------

// directorySettings: Platform → Site content's (show ISPs whose routers are all down, list before payments).
func (s *Server) directorySettings(ctx context.Context) ([2]bool, error) {
	if v, ok := directory.get("d"); ok {
		return v, nil
	}
	var v [2]bool
	err := s.DB.QueryRow(ctx, `SELECT show_unhealthy, list_without_payments FROM content_directory WHERE id = 1`).Scan(&v[0], &v[1])
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return v, err
	}
	directory.set("d", v, 5*time.Minute)
	return v, nil
}

// listable: the ISPs the public may see. Active, a router switched on (and online, unless the platform shows
// unhealthy ones), and a way to pay (a production account unless that gateway is in test mode). Three queries for
// any number of ISPs.
func (s *Server) listable(ctx context.Context, ids []string) (map[string]bool, error) {
	ok := map[string]bool{}
	if len(ids) == 0 {
		return ok, nil
	}
	dir, err := s.directorySettings(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT isp_id::text FROM routers_router WHERE isp_id = ANY($1::uuid[]) AND enabled
		GROUP BY isp_id HAVING $2 OR count(*) FILTER (WHERE status = 'online') > 0`, ids, dir[0])
	if err != nil {
		return nil, err
	}
	withRouters, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(withRouters) == 0 {
		return ok, err
	}
	if dir[1] {
		for _, id := range withRouters {
			ok[id] = true
		}
		return ok, nil
	}
	mp, err := payments.Mode(ctx, s.DB, s.Cfg.Debug, "mpesa")
	if err != nil {
		return nil, err
	}
	kk, err := payments.Mode(ctx, s.DB, s.Cfg.Debug, "kopokopo")
	if err != nil {
		return nil, err
	}
	rows, err = s.DB.Query(ctx, `SELECT c.isp_id::text FROM payments_mpesaconfig c LEFT JOIN payments_paymentprofile p ON p.isp_id = c.isp_id
		WHERE c.isp_id = ANY($1::uuid[]) AND COALESCE(p.gateway, 'mpesa') = 'mpesa' AND ($2 OR c.environment = 'production')
			AND ((`+payments.MpesaPromptsSQL+`) OR (`+payments.MpesaDirectSQL+`))
		UNION
		SELECT c.isp_id::text FROM payments_kopokopoconfig c JOIN payments_paymentprofile p ON p.isp_id = c.isp_id
		WHERE c.isp_id = ANY($1::uuid[]) AND p.gateway = 'kopokopo' AND ($3 OR c.environment = 'production') AND `+payments.K2ReadySQL,
		withRouters, s.Cfg.Debug || mp.Test(), s.Cfg.Debug || kk.Test())
	if err != nil {
		return nil, err
	}
	paying, err := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, id := range paying {
		ok[id] = true
	}
	return ok, err
}

// ---- the routes ----------------------------------------------------------------------------------------------

func (s *Server) portalRoutes() {
	s.handle("GET /portal", public, s.findProvider)
	s.handle("GET /portal/near", public, s.near)
	s.handle("GET /portal/places", public, s.publicPlaces)
	s.handle("GET /portal/coverage", public, s.coverage)
	s.handle("GET /portal/{slug}", public, s.portalPage)
	s.handle("POST /portal/{slug}/buy", public, s.portalBuy)
	s.handle("POST /portal/{slug}/pay-direct", public, s.portalPayDirect)
	s.handle("GET /portal/{slug}/payments/{tx}", public, s.portalPaymentStatus)
	s.handle("POST /portal/{slug}/voucher", public, s.portalVoucher)
	s.handle("GET /portal/{slug}/device", public, s.portalDevice)
	s.handle("POST /portal/{slug}/login", public, s.portalLogin)
	s.handle("POST /portal/{slug}/reconnect", public, s.portalReconnect)
}

// 'Customer login' on the public site: find your internet provider by name.
func (s *Server) findProvider(r *Request) (int, any, error) {
	term := strings.TrimSpace(r.URL.Query().Get("q"))
	if len([]rune(term)) < 2 {
		return 200, []any{}, nil
	}
	if err := r.limit("portal-find", r.ip, 60, time.Minute); err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(r.Context(), `SELECT id::text, name, slug FROM tenancy_isp WHERE status = 'active' AND name ILIKE $1
		ORDER BY name LIMIT 30`, "%"+likeEscape(term)+"%")
	if err != nil {
		return 0, nil, err
	}
	type found struct{ id, name, slug string }
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (found, error) {
		var f found
		return f, row.Scan(&f.id, &f.name, &f.slug)
	})
	if err != nil {
		return 0, nil, err
	}
	ids := make([]string, len(all))
	for i, f := range all {
		ids[i] = f.id
	}
	ok, err := s.listable(r.Context(), ids)
	if err != nil {
		return 0, nil, err
	}
	out := []map[string]string{}
	for _, f := range all {
		if ok[f.id] && len(out) < 8 {
			out = append(out, map[string]string{"name": f.name, "slug": f.slug})
		}
	}
	return 200, out, nil
}

func haversine(lat1, lng1, lat2, lng2 float64) float64 {
	p1, p2 := lat1*math.Pi/180, lat2*math.Pi/180
	dp, dl := p2-p1, (lng2-lng1)*math.Pi/180
	h := math.Sin(dp/2)*math.Sin(dp/2) + math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	return 6371 * 2 * math.Asin(math.Sqrt(h))
}

type site struct {
	Lat    float64 `json:"lat"`
	Lng    float64 `json:"lng"`
	Area   string  `json:"area"`
	Reach  float64 `json:"reach_km"`
	Online bool    `json:"online"`
}

type nearISP struct {
	Name            string  `json:"name"`
	Slug            string  `json:"slug"`
	Distance        float64 `json:"distance_km"`
	Sites           []site  `json:"sites"`
	CheapestHotspot *string `json:"cheapest_hotspot"`
	CheapestHome    *string `json:"cheapest_home"`
	Packages        int     `json:"packages"`
	id              string
}

// 'Internet near you': ISPs with a router site whose reach covers the visitor, nearest first, with their cheapest
// packages. The browser rounds the location to ~1 km; nothing about the visitor is stored. Cached per ~1 km cell.
func (s *Server) near(r *Request) (int, any, error) {
	lat, err1 := floatParam(r, "lat")
	lng, err2 := floatParam(r, "lng")
	if err1 != nil {
		return 0, nil, err1
	}
	if err2 != nil {
		return 0, nil, err2
	}
	if err := r.limit("portal-near", r.ip, 60, time.Minute); err != nil {
		return 0, nil, err
	}
	lat, lng = round(lat, 2), round(lng, 2)
	r.W.Header().Set("Cache-Control", "no-store")
	if !(-5.5 <= lat && lat <= 5.5 && 33.5 <= lng && lng <= 42.5) {
		return 200, rawJSON("[]"), nil
	}
	key := fmt.Sprintf("near:%d:%v:%v", nearVersion.Load(), lat, lng)
	if body, ok := nearPages.get(key); ok {
		return 200, rawJSON(body), nil
	}
	dlat := nearKM / 111.0
	dlng := nearKM / (111.0 * math.Max(0.2, math.Cos(lat*math.Pi/180)))
	rows, err := s.DB.Query(r.Context(), `SELECT r.isp_id::text, i.name, i.slug, r.latitude::float8, r.longitude::float8, r.status = 'online',
			r.site, r.reach_km::float8
		FROM routers_router r JOIN tenancy_isp i ON i.id = r.isp_id
		WHERE i.status = 'active' AND r.enabled AND r.latitude IS NOT NULL AND r.latitude BETWEEN $1 AND $2
			AND r.longitude BETWEEN $3 AND $4 ORDER BY r.name LIMIT 400`, lat-dlat, lat+dlat, lng-dlng, lng+dlng)
	if err != nil {
		return 0, nil, err
	}
	isps := map[string]*nearISP{}
	var order []string
	for rows.Next() {
		var id, name, slug string
		var st site
		if err := rows.Scan(&id, &name, &slug, &st.Lat, &st.Lng, &st.Online, &st.Area, &st.Reach); err != nil {
			rows.Close()
			return 0, nil, err
		}
		d := haversine(lat, lng, st.Lat, st.Lng)
		if d > st.Reach {
			continue // this site doesn't reach the visitor
		}
		e, ok := isps[id]
		if !ok {
			e = &nearISP{Name: name, Slug: slug, Distance: d, id: id}
			isps[id] = e
			order = append(order, id)
		}
		e.Distance = math.Min(e.Distance, d)
		e.Sites = append(e.Sites, st)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	ok, err := s.listable(r.Context(), order)
	if err != nil {
		return 0, nil, err
	}
	var list []*nearISP
	var shown []string
	for _, id := range order {
		if ok[id] {
			list = append(list, isps[id])
			shown = append(shown, id)
		}
	}
	if len(list) > 0 {
		rows, err := s.DB.Query(r.Context(), `SELECT isp_id::text, (min(price) FILTER (WHERE kind = 'hotspot'))::text,
				(min(price) FILTER (WHERE kind = 'pppoe'))::text, count(*)
			FROM packages_package WHERE isp_id = ANY($1::uuid[]) AND is_active GROUP BY isp_id`, shown)
		if err != nil {
			return 0, nil, err
		}
		for rows.Next() {
			var id string
			var hot, home *string
			var n int
			if err := rows.Scan(&id, &hot, &home, &n); err != nil {
				rows.Close()
				return 0, nil, err
			}
			if e := isps[id]; e != nil {
				e.CheapestHotspot, e.CheapestHome, e.Packages = hot, home, n
			}
		}
		rows.Close()
		for _, e := range list {
			e.Distance = round(e.Distance, 1)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Distance < list[j].Distance })
	if len(list) > 12 {
		list = list[:12]
	}
	if list == nil {
		list = []*nearISP{}
	}
	body, _ := json.Marshal(list)
	nearPages.set(key, body, time.Minute)
	return 200, rawJSON(body), nil
}

func floatParam(r *Request, name string) (float64, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return 0, invalid(name, "Field required")
	}
	var v float64
	if _, err := fmt.Sscan(raw, &v); err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, invalid(name, "Input should be a valid number")
	}
	return v, nil
}

// Place search for the public site: Kenya only, cached a day, rate-limited. Without Photon the page still has its
// built-in list of areas, so a failure answers an empty list.
func (s *Server) publicPlaces(r *Request) (int, any, error) {
	q := r.URL.Query().Get("q")
	if len([]rune(strings.TrimSpace(q))) < 2 {
		return 200, []any{}, nil
	}
	if err := r.limit("portal-places", r.ip, 40, time.Minute); err != nil {
		return 0, nil, err
	}
	found, err := PlacesFor(r.Context(), q)
	out := []map[string]any{}
	if err == nil {
		for _, p := range found {
			out = append(out, map[string]any{"name": p.Name, "detail": p.Detail, "lat": p.Latitude, "lng": p.Longitude})
		}
	}
	return 200, out, nil
}

// Every listed provider's router sites, for the public map's first view. One cached answer for everyone.
func (s *Server) coverage(r *Request) (int, any, error) {
	r.W.Header().Set("Cache-Control", "public, max-age=60")
	key := fmt.Sprintf("coverage:%d", nearVersion.Load())
	if body, ok := nearPages.get(key); ok {
		return 200, rawJSON(body), nil
	}
	rows, err := s.DB.Query(r.Context(), `SELECT r.isp_id::text, i.name, i.slug, r.latitude::float8, r.longitude::float8, r.site,
			r.reach_km::float8, r.status = 'online'
		FROM routers_router r JOIN tenancy_isp i ON i.id = r.isp_id
		WHERE i.status = 'active' AND r.enabled AND r.latitude IS NOT NULL ORDER BY r.name LIMIT 3000`)
	if err != nil {
		return 0, nil, err
	}
	type cov struct {
		ISP    string  `json:"isp"`
		Slug   string  `json:"slug"`
		Lat    float64 `json:"lat"`
		Lng    float64 `json:"lng"`
		Area   string  `json:"area"`
		Reach  float64 `json:"reach_km"`
		Online bool    `json:"online"`
		id     string
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (cov, error) {
		var c cov
		return c, row.Scan(&c.id, &c.ISP, &c.Slug, &c.Lat, &c.Lng, &c.Area, &c.Reach, &c.Online)
	})
	if err != nil {
		return 0, nil, err
	}
	seen := map[string]bool{}
	var ids []string
	for _, c := range all {
		if !seen[c.id] {
			seen[c.id] = true
			ids = append(ids, c.id)
		}
	}
	ok, err := s.listable(r.Context(), ids)
	if err != nil {
		return 0, nil, err
	}
	out := []cov{}
	for _, c := range all {
		if ok[c.id] {
			out = append(out, c)
		}
	}
	body, _ := json.Marshal(out)
	nearPages.set(key, body, 5*time.Minute)
	return 200, rawJSON(body), nil
}

// ---- an ISP's page ---------------------------------------------------------------------------------------------

type portalISP struct {
	ID, Name, Slug, Phone, Wifi string
	Vouchers                    bool
}

var errNoHotspot = func() *Error { return Fail(404, "not_found", "This hotspot isn't available.") }

func (s *Server) portalISP(ctx context.Context, slug string) (*portalISP, error) {
	i := &portalISP{}
	var addons []byte
	err := s.DB.QueryRow(ctx, `SELECT id::text, name, slug, phone, wifi_name, COALESCE(addons, '{}') FROM tenancy_isp
		WHERE slug = $1 AND status = 'active'`, slug).Scan(&i.ID, &i.Name, &i.Slug, &i.Phone, &i.Wifi, &addons)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoHotspot()
	}
	if err != nil {
		return nil, err
	}
	var a map[string]any
	_ = json.Unmarshal(addons, &a)
	i.Vouchers = truthy(a["vouchers"])
	return i, nil
}

// truthy: Python's bool() of a JSON value.
func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case float64:
		return t != 0
	case string:
		return t != ""
	case []any:
		return len(t) > 0
	case map[string]any:
		return len(t) > 0
	}
	return true
}

// wifiName: a valid Wi-Fi name: printable, single spaces, at most 32 bytes (routers' wifi_name_or_default).
func wifiName(name string) string {
	clean := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, name)), " ")
	for len(clean) > 32 {
		rs := []rune(clean)
		clean = strings.TrimRightFunc(string(rs[:len(rs)-1]), unicode.IsSpace)
	}
	if clean == "" {
		return "Wi-Fi"
	}
	return clean
}

func (s *Server) portalPage(r *Request) (int, any, error) {
	slug := r.PathValue("slug")
	r.W.Header().Set("Cache-Control", "no-store")
	if body, ok := portalPages.get(slug); ok {
		return 200, rawJSON(body), nil
	}
	isp, err := s.portalISP(r.Context(), slug)
	if err != nil {
		return 0, nil, err
	}
	setup, err := payments.ConfigOf(r.Context(), s.DB, &isp.ID)
	if err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(r.Context(), `SELECT p.id::text, p.name, p.description, p.price::text, p.validity_value, p.validity_unit,
			b.download_kbps, p.shared_users, p.data_limit_mb
		FROM packages_package p JOIN packages_bandwidth b ON b.id = p.bandwidth_id
		WHERE p.isp_id = $1 AND p.kind = 'hotspot' AND p.is_active ORDER BY p.price LIMIT 50`, isp.ID)
	if err != nil {
		return 0, nil, err
	}
	type pkgOut struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Price       string `json:"price"`
		Value       int    `json:"validity_value"`
		Unit        string `json:"validity_unit"`
		Kbps        int    `json:"download_kbps"`
		Devices     int    `json:"devices"`
		DataMB      *int   `json:"data_limit_mb"`
	}
	pkgs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (pkgOut, error) {
		var p pkgOut
		return p, row.Scan(&p.ID, &p.Name, &p.Description, &p.Price, &p.Value, &p.Unit, &p.Kbps, &p.Devices, &p.DataMB)
	})
	if err != nil {
		return 0, nil, err
	}
	if pkgs == nil {
		pkgs = []pkgOut{}
	}
	wifi := isp.Wifi
	if wifi == "" {
		wifi = isp.Name
	}
	body, _ := json.Marshal(map[string]any{
		"isp":      map[string]string{"name": isp.Name, "slug": isp.Slug, "wifi_name": wifiName(wifi), "support": isp.Phone},
		"payments": setup.Prompt() || setup.DirectReady(),
		"ways":     setup.Ways(),
		"vouchers": isp.Vouchers,
		"packages": pkgs,
	})
	portalPages.set(slug, body, portalTTL)
	return 200, rawJSON(body), nil
}

// ---- buying -----------------------------------------------------------------------------------------------------

var macRe = regexp.MustCompile(`^([0-9A-F]{2})[:-]?([0-9A-F]{2})[:-]?([0-9A-F]{2})[:-]?([0-9A-F]{2})[:-]?([0-9A-F]{2})[:-]?([0-9A-F]{2})$`)

// NormalizeMAC: aa-bb-cc-dd-ee-ff / aabbccddeeff / AA:BB:... -> AA:BB:CC:DD:EE:FF, or "".
func NormalizeMAC(raw string) string {
	m := macRe.FindStringSubmatch(strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(raw)), ".", ""))
	if m == nil {
		return ""
	}
	return strings.Join(m[1:], ":")
}

const badMAC = "We couldn't read this device's address. Reconnect to the Wi-Fi and try again."

type buyIn struct {
	MAC       *string `json:"mac"`
	Phone     *string `json:"phone"`
	PackageID *string `json:"package_id"`
}

func (b *buyIn) check() error {
	switch {
	case b.MAC == nil:
		return invalid("mac", "Field required")
	case len([]rune(*b.MAC)) > 20:
		return invalid("mac", "String should have at most 20 characters")
	case NormalizeMAC(*b.MAC) == "":
		return invalid("mac", badMAC)
	case b.Phone == nil:
		return invalid("phone", "Field required")
	case len([]rune(*b.Phone)) > 20:
		return invalid("phone", "String should have at most 20 characters")
	case payments.NormalizePhone(*b.Phone) == "":
		return invalid("phone", "Enter your Safaricom number, e.g. 0712 345 678.")
	case b.PackageID == nil:
		return invalid("package_id", "Field required")
	case !isUUID(*b.PackageID):
		return invalid("package_id", "Input should be a valid UUID")
	}
	*b.MAC, *b.Phone = NormalizeMAC(*b.MAC), payments.NormalizePhone(*b.Phone)
	return nil
}

type hotspotPkg struct {
	ID, Name string
	Price    int64
}

func (s *Server) hotspotPackage(ctx context.Context, isp, id string) (*hotspotPkg, error) {
	p := &hotspotPkg{}
	var price string
	err := s.DB.QueryRow(ctx, `SELECT id::text, name, price::text FROM packages_package
		WHERE isp_id = $1 AND id = $2 AND kind = 'hotspot' AND is_active`, isp, id).Scan(&p.ID, &p.Name, &price)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Fail(400, "package_unavailable", "That package isn't available any more. Pick another.")
	}
	if err != nil {
		return nil, err
	}
	p.Price, err = billing.Cents(price)
	return p, err
}

const loginAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789" // no 0/O, 1/I/L: easy to read off a screen or card

func loginCode() string {
	b := make([]byte, 6)
	for i := range b {
		for {
			var x [1]byte
			_, _ = rand.Read(x[:])
			if int(x[0]) < 248 { // 248 = 8·31: no bias
				b[i] = loginAlphabet[int(x[0])%len(loginAlphabet)]
				break
			}
		}
	}
	return string(b)
}

// device: the hotspot customer for this device, created the first time it buys (with a login code no one in the
// ISP has, ignoring case). Two taps at once make one customer.
func (s *Server) device(ctx context.Context, isp, mac, phone string) (string, error) {
	var id, current string
	err := s.DB.QueryRow(ctx, `SELECT id::text, phone FROM subscribers_subscriber WHERE isp_id = $1 AND kind = 'hotspot' AND mac_address = $2`,
		isp, mac).Scan(&id, &current)
	if err == nil {
		if phone != "" && phone != current {
			_, err = s.DB.Exec(ctx, `UPDATE subscribers_subscriber SET phone = $2 WHERE id = $1`, id, phone)
		}
		return id, err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	for range 20 {
		code := loginCode()
		err = s.DB.QueryRow(ctx, `INSERT INTO subscribers_subscriber (created_at, updated_at, id, kind, full_name, phone, email, location,
				username, password_enc, mac_address, notes, is_disabled, isp_id, credit, county, subcounty, ward)
			SELECT now(), now(), gen_random_uuid(), 'hotspot', '', $3, '', '', $4::text, '', $2, '', false, $1, 0, '', '', ''
			WHERE NOT EXISTS (SELECT 1 FROM subscribers_subscriber WHERE isp_id = $1 AND upper(username) = $4::text)
			ON CONFLICT DO NOTHING RETURNING id::text`, isp, mac, phone, code).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		// the device was registered by a second tap, or the code is taken: look again
		err = s.DB.QueryRow(ctx, `SELECT id::text FROM subscribers_subscriber WHERE isp_id = $1 AND kind = 'hotspot' AND mac_address = $2`,
			isp, mac).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
	}
	return "", errors.New("no free login code")
}

func paymentError(err error) error {
	var refused *payments.Refused
	if errors.As(err, &refused) {
		return Fail(400, refused.Code, refused.Message)
	}
	return err
}

func (s *Server) startPortalPayment(r *Request, direct bool) (int, any, error) {
	var in buyIn
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if err := in.check(); err != nil {
		return 0, nil, err
	}
	if direct {
		if err := r.limit("portal-buy-ip", r.ip, 20, 10*time.Minute); err != nil {
			return 0, nil, err
		}
	} else {
		if err := r.limit("portal-buy-ip", r.ip, 10, 10*time.Minute); err != nil {
			return 0, nil, err
		}
		if err := r.limit("portal-buy-phone", *in.Phone, 5, 10*time.Minute); err != nil {
			return 0, nil, err
		}
	}
	isp, err := s.portalISP(r.Context(), r.PathValue("slug"))
	if err != nil {
		return 0, nil, err
	}
	p, err := s.hotspotPackage(r.Context(), isp.ID, *in.PackageID)
	if err != nil {
		return 0, nil, err
	}
	if !direct {
		setup, err := payments.ConfigOf(r.Context(), s.DB, &isp.ID)
		if err != nil {
			return 0, nil, err
		}
		if !setup.Prompt() {
			return 0, nil, Fail(400, "payments_off", "This hotspot isn't sending M-Pesa prompts. Pay at the till or paybill shown, or use a voucher.")
		}
	}
	sub, err := s.device(r.Context(), isp.ID, *in.MAC, *in.Phone)
	if err != nil {
		return 0, nil, err
	}
	meta := map[string]any{"subscriber_id": sub, "package_id": p.ID, "portal": true}
	ref := string([]rune(p.Name)[:min(12, len([]rune(p.Name)))])
	if direct {
		t, err := payments.Direct(r.Context(), s.DB, s.Cfg.Debug, isp.ID, "subscriber", *in.Phone, p.Price, ref, meta)
		if err != nil {
			return 0, nil, paymentError(err)
		}
		return 202, map[string]any{"id": t.ID, "token": t.Token, "kind": t.Kind, "number": t.Number, "account": t.Account,
			"amount": t.Charged}, nil
	}
	t, err := payments.Request(r.Context(), s.DB, s.Cfg.Debug, isp.ID, "subscriber", *in.Phone, p.Price, ref, meta)
	if err != nil {
		return 0, nil, paymentError(err)
	}
	return 202, map[string]any{"id": t.ID, "token": t.Token, "amount": t.Amount, "charged": t.Charged, "test_mode": t.TestMode}, nil
}

func (s *Server) portalBuy(r *Request) (int, any, error)       { return s.startPortalPayment(r, false) }
func (s *Server) portalPayDirect(r *Request) (int, any, error) { return s.startPortalPayment(r, true) }

// ---- after paying: status, and coming back ----------------------------------------------------------------------

// Reasons a customer can act on. Anything else is the ISP's setup and stays off the customer's screen.
var customerReasons = map[string]bool{"1": true, "1032": true, "1037": true, "2001": true, "1019": true, "1001": true,
	"1025": true, "k2_failed": true, "timeout": true, "no_payment": true}

const genericFailure = "Payments aren't working on this hotspot right now. Please try again later or ask for a voucher."

type status struct {
	Status        string  `json:"status"`
	FailureReason string  `json:"failure_reason"`
	Online        bool    `json:"online"`
	ExpiresAt     *string `json:"expires_at"`
	Package       string  `json:"package"`
	Username      string  `json:"username"`
}

type hotspotSub struct {
	ID, Kind, Username, MAC, Package, Label string
	Expires                                 *time.Time
	Disabled                                bool
}

func (h *hotspotSub) onlineAllowed() bool {
	return !h.Disabled && h.Expires != nil && h.Expires.After(time.Now())
}

func (h *hotspotSub) online() status {
	when := payments.PyTime(*h.Expires)
	return status{Status: "paid", Online: true, ExpiresAt: &when, Package: h.Package, Username: h.Username}
}

const subSelect = `SELECT s.id::text, s.kind, s.username, s.mac_address, COALESCE(p.name, ''), s.expires_at, s.is_disabled,
		COALESCE(NULLIF(s.username, ''), NULLIF(s.mac_address, ''), NULLIF(s.full_name, ''), s.id::text)
	FROM subscribers_subscriber s LEFT JOIN packages_package p ON p.id = s.package_id `

func (s *Server) loadSub(ctx context.Context, where subWhere, args ...any) (*hotspotSub, error) {
	h := &hotspotSub{}
	err := s.DB.QueryRow(ctx, subSelect+string(where)+` ORDER BY s.created_at DESC LIMIT 1`, args...).Scan(&h.ID, &h.Kind, &h.Username, &h.MAC, &h.Package, &h.Expires, &h.Disabled, &h.Label)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return h, err
}

// subWhere is SQL written in this file (a typed constant), never text from a request.
type subWhere string

const (
	subByID        subWhere = `WHERE s.id = $1`
	subByIDInISP   subWhere = `WHERE s.id = $1 AND s.isp_id = $2`
	subByLogin     subWhere = `WHERE s.isp_id = $1 AND s.kind = 'hotspot' AND upper(s.username) = upper($2)`
	subByDeviceISP subWhere = `WHERE s.isp_id = $1 AND s.kind = 'hotspot' AND s.mac_address = $2`
	subByDevice    subWhere = `JOIN tenancy_isp i ON i.id = s.isp_id WHERE i.slug = $1 AND s.kind = 'hotspot' AND s.mac_address = $2`
)

func (s *Server) portalPaymentStatus(r *Request) (int, any, error) {
	id := r.PathValue("tx")
	if !isUUID(id) {
		return 0, nil, invalid("path.tx_id", "Input should be a valid UUID")
	}
	var st, token, code, reason string
	var fulfilled bool
	var meta map[string]any
	err := s.DB.QueryRow(r.Context(), `SELECT t.status, t.public_token, t.result_code, t.failure_reason, t.fulfilled_at IS NOT NULL, t.meta
		FROM payments_mpesatransaction t JOIN tenancy_isp i ON i.id = t.isp_id WHERE t.id = $1 AND i.slug = $2`,
		id, r.PathValue("slug")).Scan(&st, &token, &code, &reason, &fulfilled, &meta)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && subtle.ConstantTimeCompare([]byte(token), []byte(r.URL.Query().Get("token"))) != 1) {
		return 0, nil, Fail(404, "not_found", "Payment not found.")
	}
	if err != nil {
		return 0, nil, err
	}
	out := status{Status: st}
	if st == "failed" {
		out.FailureReason = genericFailure
		if customerReasons[code] {
			out.FailureReason = reason
		}
	}
	if sid, _ := meta["subscriber_id"].(string); st == "paid" && fulfilled && isUUID(sid) {
		sub, err := s.loadSub(r.Context(), subByID, sid)
		if err != nil {
			return 0, nil, err
		}
		if sub != nil && sub.onlineAllowed() {
			out = sub.online()
		}
	}
	return 200, out, nil
}

func (s *Server) portalVoucher(r *Request) (int, any, error) {
	var in struct {
		MAC  *string `json:"mac"`
		Code *string `json:"code"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	switch {
	case in.MAC == nil:
		return 0, nil, invalid("mac", "Field required")
	case len([]rune(*in.MAC)) > 20:
		return 0, nil, invalid("mac", "String should have at most 20 characters")
	case NormalizeMAC(*in.MAC) == "":
		return 0, nil, invalid("mac", badMAC)
	case in.Code == nil:
		return 0, nil, invalid("code", "Field required")
	case len([]rune(*in.Code)) < 4:
		return 0, nil, invalid("code", "String should have at least 4 characters")
	case len([]rune(*in.Code)) > 20:
		return 0, nil, invalid("code", "String should have at most 20 characters")
	}
	mac := NormalizeMAC(*in.MAC)
	// Guessing codes is the attack: few tries per network address and per device.
	if err := r.limit("portal-voucher-ip", r.ip, 10, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	if err := r.limit("portal-voucher-mac", mac, 6, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	isp, err := s.portalISP(r.Context(), r.PathValue("slug"))
	if err != nil {
		return 0, nil, err
	}
	sub, err := s.device(r.Context(), isp.ID, mac, "")
	if err != nil {
		return 0, nil, err
	}
	if !isp.Vouchers {
		return 0, nil, Fail(400, "vouchers_disabled", "Vouchers are off for your business. Switch them on in Settings → General.")
	}
	code := strings.NewReplacer("-", "", " ", "").Replace(strings.ToUpper(strings.TrimSpace(*in.Code)))
	if err := s.redeem(r.Context(), isp.ID, code, sub, nil); err != nil {
		return 0, nil, err
	}
	h, err := s.loadSub(r.Context(), subByID, sub)
	if err != nil {
		return 0, nil, err
	}
	return 200, h.online(), nil
}

var kindLabel = map[string]string{"hotspot": "Hotspot", "pppoe": "PPPoE"}

// redeem uses a voucher for a customer. Each code works once: checked and used in one locked step.
func (s *Server) redeem(ctx context.Context, isp, code, sub string, actor *string) error {
	field := map[string]any{"field": "code"}
	return pgx.BeginFunc(ctx, s.DB, func(q pgx.Tx) error {
		var id, vstatus, pkgID, pkgKind, subKind string
		var validUntil *time.Time
		var unit, price *string
		err := q.QueryRow(ctx, `SELECT v.id::text, v.status, b.valid_until, b.unit_price::text, p.id::text, p.kind, p.price::text,
				(SELECT kind FROM subscribers_subscriber WHERE id = $3)
			FROM subscribers_voucher v JOIN subscribers_voucherbatch b ON b.id = v.batch_id JOIN packages_package p ON p.id = v.package_id
			WHERE v.isp_id = $1 AND v.code = $2 FOR UPDATE OF v`, isp, code, sub).
			Scan(&id, &vstatus, &validUntil, &unit, &pkgID, &pkgKind, &price, &subKind)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return Fail(400, "voucher_invalid", "That code doesn't exist. Check it and try again.").With(field)
		case err != nil:
			return err
		case vstatus == "used":
			return Fail(400, "voucher_used", "That code has already been used.").With(field)
		case vstatus == "void" || (validUntil != nil && validUntil.Before(time.Now())):
			return Fail(400, "voucher_expired", "That code is no longer valid.").With(field)
		case pkgKind != subKind:
			return Fail(400, "voucher_wrong_kind", "That code is for "+kindLabel[pkgKind]+" customers.").With(field)
		}
		if unit != nil {
			price = unit
		}
		cents, err := billing.Cents(*price)
		if err != nil {
			return err
		}
		p, err := payments.LoadPackage(ctx, q, isp, pkgID)
		if err != nil {
			return err
		}
		if err := payments.AssignPackageBy(ctx, q, sub, p, "voucher", cents, nil, actor); err != nil {
			return err
		}
		_, err = q.Exec(ctx, `UPDATE subscribers_voucher SET status = 'used', used_by_id = $2, used_at = now(), updated_at = now() WHERE id = $1`, id, sub)
		return err
	})
}

// The router sent a device here that has bought before: welcome it back. The login code comes back only while its
// package runs, which is all the router needs to let it on.
func (s *Server) portalDevice(r *Request) (int, any, error) {
	type deviceOut struct {
		Known     bool    `json:"known"`
		Online    bool    `json:"online"`
		Package   string  `json:"package"`
		ExpiresAt *string `json:"expires_at"`
		EndedAt   *string `json:"ended_at"`
		Username  string  `json:"username"`
	}
	mac := NormalizeMAC(r.URL.Query().Get("mac"))
	if mac == "" {
		return 200, deviceOut{}, nil
	}
	if err := r.limit("portal-device-ip", r.ip, 30, time.Minute); err != nil {
		return 0, nil, err
	}
	sub, err := s.loadSub(r.Context(), subByDevice, r.PathValue("slug"), mac)
	if err != nil || sub == nil {
		return 200, deviceOut{}, err
	}
	if !sub.onlineAllowed() {
		out := deviceOut{Known: true, Package: sub.Package}
		if sub.Expires != nil {
			t := payments.PyTime(*sub.Expires)
			out.EndedAt = &t
		}
		return 200, out, nil
	}
	o := sub.online()
	return 200, deviceOut{Known: true, Online: true, Package: o.Package, ExpiresAt: o.ExpiresAt, Username: o.Username}, nil
}

func cannot(message, code, field string) error {
	return Fail(400, code, message).With(map[string]any{"field": field})
}

func loginUsable(sub *hotspotSub, field string) (int, any, error) {
	if sub.Disabled {
		return 0, nil, cannot("This login has been switched off. Call support for help.", "login_disabled", field)
	}
	if !sub.onlineAllowed() {
		when := " hasn't started"
		if sub.Expires != nil {
			when = " ended " + sub.Expires.In(messages.Nairobi).Format("2 Jan, 15:04")
		}
		return 0, nil, cannot("Your package"+when+". Choose a package under Plans to get back online.", "login_expired", field)
	}
	return 200, sub.online(), nil
}

// Sign in with a username (a name staff gave, or the code from buying; the password is the same) on another phone,
// after the phone changed its address, or the first time after staff added them.
func (s *Server) portalLogin(r *Request) (int, any, error) {
	var in struct {
		Username *string `json:"username"`
		MAC      *string `json:"mac"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	switch {
	case in.Username == nil:
		return 0, nil, invalid("username", "Field required")
	case len([]rune(*in.Username)) < 3:
		return 0, nil, invalid("username", "String should have at least 3 characters")
	case len([]rune(*in.Username)) > 64:
		return 0, nil, invalid("username", "String should have at most 64 characters")
	case in.MAC != nil && len([]rune(*in.MAC)) > 20:
		return 0, nil, invalid("mac", "String should have at most 20 characters")
	}
	if err := r.limit("portal-login-ip", r.ip, 15, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	isp, err := s.portalISP(r.Context(), r.PathValue("slug"))
	if err != nil {
		return 0, nil, err
	}
	name := strings.ReplaceAll(strings.TrimSpace(*in.Username), " ", "")
	sub, err := s.loadSub(r.Context(), subByLogin, isp.ID, name)
	if err != nil {
		return 0, nil, err
	}
	if sub == nil {
		return 0, nil, cannot("We don't know that username. Check it with your provider, or against your SMS or receipt.", "login_unknown", "username")
	}
	if !sub.Disabled && in.MAC != nil {
		if err := s.linkDevice(r.Context(), isp.ID, sub, *in.MAC); err != nil {
			return 0, nil, err
		}
	}
	return loginUsable(sub, "username")
}

// linkDevice: a customer staff added without their device's MAC: the first device they sign in on becomes theirs.
// The device moves over from an older account only when that account's package isn't running; never from a live one.
func (s *Server) linkDevice(ctx context.Context, isp string, sub *hotspotSub, raw string) error {
	mac := NormalizeMAC(raw)
	if sub.MAC != "" || mac == "" {
		return nil
	}
	holder, err := s.loadSub(ctx, subByDeviceISP+` AND s.id <> $3`, isp, mac, sub.ID)
	if err != nil {
		return err
	}
	if holder != nil && holder.onlineAllowed() {
		return nil
	}
	audit := `INSERT INTO audit_auditlog (action, isp_id, target_type, target_id, target_label, payload, created_at)
		VALUES ($1, $2, 'Subscriber', $3, $4, $5, now())`
	err = pgx.BeginFunc(ctx, s.DB, func(q pgx.Tx) error {
		if holder != nil {
			if _, err := q.Exec(ctx, `UPDATE subscribers_subscriber SET mac_address = '' WHERE id = $1 AND mac_address = $2`, holder.ID, mac); err != nil {
				return err
			}
			if _, err := q.Exec(ctx, audit, "subscriber.device_moved", isp, holder.ID, cut(holder.Label, 120),
				map[string]any{"mac": mac, "to": sub.ID}); err != nil {
				return err
			}
		}
		tag, err := q.Exec(ctx, `UPDATE subscribers_subscriber SET mac_address = $2 WHERE id = $1 AND mac_address = ''`, sub.ID, mac)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		sub.MAC = mac
		_, err = q.Exec(ctx, audit, "subscriber.device_linked", isp, sub.ID, cut(sub.Label, 120), map[string]any{"mac": mac})
		return err
	})
	if isUniqueViolation(err) { // the same device signing in to two names at once
		return nil
	}
	return err
}

// Already paid but not online (closed the page, new phone, forgot the code): the M-Pesa receipt finds what they bought.
func (s *Server) portalReconnect(r *Request) (int, any, error) {
	var in struct {
		Receipt *string `json:"receipt"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	switch {
	case in.Receipt == nil:
		return 0, nil, invalid("receipt", "Field required")
	case len([]rune(*in.Receipt)) < 8:
		return 0, nil, invalid("receipt", "String should have at least 8 characters")
	case len([]rune(*in.Receipt)) > 20:
		return 0, nil, invalid("receipt", "String should have at most 20 characters")
	}
	if err := r.limit("portal-reconnect-ip", r.ip, 10, 15*time.Minute); err != nil {
		return 0, nil, err
	}
	isp, err := s.portalISP(r.Context(), r.PathValue("slug"))
	if err != nil {
		return 0, nil, err
	}
	receipt := strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(*in.Receipt)), " ", "")
	var meta map[string]any
	var fulfilled bool
	var fulfilError string
	err = s.DB.QueryRow(r.Context(), `SELECT meta, fulfilled_at IS NOT NULL, fulfil_error FROM payments_mpesatransaction
		WHERE isp_id = $1 AND receipt = $2 AND status = 'paid' LIMIT 1`, isp.ID, receipt).Scan(&meta, &fulfilled, &fulfilError)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, cannot("We can't find M-Pesa receipt "+receipt+" for "+isp.Name+". Check it in your M-Pesa message. Just paid? Give it a minute.",
			"receipt_unknown", "receipt")
	}
	if err != nil {
		return 0, nil, err
	}
	if truthy(meta["needs_customer"]) {
		return 0, nil, cannot("We received this payment but couldn't tell which package it was for. Call support and we'll switch you on.",
			"receipt_unmatched", "receipt")
	}
	var sub *hotspotSub
	if sid, _ := meta["subscriber_id"].(string); isUUID(sid) {
		if sub, err = s.loadSub(r.Context(), subByIDInISP, sid, isp.ID); err != nil {
			return 0, nil, err
		}
	}
	if sub == nil {
		if !fulfilled && fulfilError == "" {
			return 0, nil, cannot("Payment found. We're switching it on: try again in a moment.", "receipt_pending", "receipt")
		}
		return 0, nil, cannot("This payment isn't for a Wi-Fi package. Call support for help.", "receipt_other", "receipt")
	}
	if sub.Kind != "hotspot" {
		return 0, nil, cannot("This receipt is for a home internet account, not the Wi-Fi.", "receipt_other", "receipt")
	}
	return loginUsable(sub, "receipt")
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
