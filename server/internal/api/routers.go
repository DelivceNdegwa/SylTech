package api

// Routers (apps/routers/api.py, platform_api.py and setup_api.py): an ISP's routers, their setup scripts, charts and
// map, Syltech's view of every network, and the setup templates. The tunnel hubs read the routers table every few
// seconds, so adding, re-keying or deleting a router needs no message to them; the hotspot and PPPoE setups are
// picked up the same way (a "pending" state is the queue).

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"syltech/internal/geo"
	"syltech/internal/routers"
)

var (
	routerWriteRoles = []string{"owner", "admin", "technician"}
	routerStatuses   = roles{"pending": true, "connecting": true, "online": true, "offline": true, "error": true}
	routerModes      = roles{"hotspot": true, "pppoe": true, "both": true}
	apiUsername      = regexp.MustCompile(`^[A-Za-z0-9_.-]*$`)
	tunnelLabels     = map[string]string{"wireguard": "WireGuard (RouterOS 7)", "openvpn": "OpenVPN (RouterOS 6)"}
	mapCache         = newCache[any](256)
)

const (
	setupSalt   = "syltech.router-setup"
	setupMaxAge = 7 * 24 * time.Hour // the starter's download link works for a week, and only until credentials change
	// letters and digits only: nothing that needs escaping inside a RouterOS quoted string
	routerPasswordChars = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

func (s *Server) routerRoutes() {
	s.handle("GET /routers", ispAuth, s.listRouters)
	s.handle("POST /routers", ispAuth, s.createRouter)
	s.handle("GET /routers/map", ispAuth, s.routersMap)
	s.handle("POST /routers/wifi/apply-all", ispAuth, s.wifiEverywhere)
	s.handle("GET /routers/setup/{token}/{file}", public, s.setupDownload)
	s.handle("GET /routers/{id}", ispAuth, s.getRouter)
	s.handle("PATCH /routers/{id}", ispAuth, s.updateRouter)
	s.handle("DELETE /routers/{id}", ispAuth, s.deleteRouter)
	s.handle("POST /routers/{id}/wifi", ispAuth, s.setWifi)
	s.handle("POST /routers/{id}/hotspot", ispAuth, s.retrySetup("hotspot"))
	s.handle("POST /routers/{id}/pppoe", ispAuth, s.retrySetup("pppoe"))
	s.handle("GET /routers/{id}/setup-script", ispAuth, s.setupScript)
	s.handle("POST /routers/{id}/check", ispAuth, s.checkRouter)
	s.handle("POST /routers/{id}/rotate-credentials", ispAuth, s.rotateRouter)
	s.handle("GET /routers/{id}/samples", ispAuth, s.routerSamples)
	s.handle("GET /routers/{id}/reliability", ispAuth, s.routerReliability)
	s.handle("GET /platform/network", platAuth, s.networkList)
	s.handle("GET /platform/network/map", platAuth, s.networkMap)
	s.handle("GET /platform/router-setup", platAuth, s.setupTemplates)
	s.handle("POST /platform/router-setup/{key}/preview", platAuth, s.previewTemplate)
	s.handle("PUT /platform/router-setup/{key}", platAuth, s.saveTemplate)
	s.handle("POST /platform/router-setup/{key}/reset", platAuth, s.resetTemplate)
	s.handle("GET /platform/router-setup/{key}/history", platAuth, s.templateHistory)
	s.handle("POST /platform/router-setup/{key}/restore/{version}", platAuth, s.restoreTemplate)
}

// ---- reading -------------------------------------------------------------------------------------------------

type eventOut struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Created Time   `json:"created_at"`
}

type routerOut struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Site          string          `json:"site"`
	Lat           *float64        `json:"latitude"`
	Lng           *float64        `json:"longitude"`
	County        string          `json:"county"`
	Subcounty     string          `json:"subcounty"`
	Ward          string          `json:"ward"`
	Tunnel        string          `json:"tunnel"`
	WifiName      string          `json:"wifi_name"`
	WifiDefault   string          `json:"wifi_default"`
	Radios        json.RawMessage `json:"radios"`
	WifiError     string          `json:"wifi_error"`
	HotspotState  string          `json:"hotspot_state"`
	HotspotNote   string          `json:"hotspot_note"`
	PPPoEState    string          `json:"pppoe_state"`
	PPPoENote     string          `json:"pppoe_note"`
	Reach         float64         `json:"reach_km"`
	Mode          string          `json:"mode"`
	Status        string          `json:"status"`
	Connection    string          `json:"connection"`
	Enabled       bool            `json:"enabled"`
	DownSince     *Time           `json:"down_since"`
	VPNIP         *string         `json:"vpn_ip"`
	Host          string          `json:"host"`
	Identity      string          `json:"identity"`
	Board         string          `json:"board_name"`
	Model         string          `json:"model"`
	Serial        string          `json:"serial"`
	ROS           string          `json:"ros_version"`
	Arch          string          `json:"architecture"`
	Uptime        string          `json:"uptime"`
	CPU           *int            `json:"cpu_load"`
	MemTotal      *int64          `json:"memory_total"`
	MemFree       *int64          `json:"memory_free"`
	Ports         json.RawMessage `json:"ports"`
	Stats         json.RawMessage `json:"stats"`
	LastHandshake *Time           `json:"last_handshake_at"`
	LastSeen      *Time           `json:"last_seen_at"`
	FirstOnline   *Time           `json:"first_online_at"`
	LastError     string          `json:"last_error"`
	Created       Time            `json:"created_at"`
	Events        any             `json:"events,omitempty"` // detail only: a list, empty included

	isp string
}

const routerCols = `r.id::text, r.name, r.site, r.latitude::float8, r.longitude::float8, r.county, r.subcounty, r.ward,
	r.tunnel, r.wifi_name, r.radios, r.wifi_error, r.hotspot_state, r.hotspot_note, r.pppoe_state, r.pppoe_note,
	r.reach_km::float8, r.mode, r.status, r.connection, r.enabled,
	(SELECT i.started_at FROM routers_routerincident i WHERE i.router_id = r.id AND i.ended_at IS NULL LIMIT 1),
	host(r.vpn_ip), r.host, r.identity, r.board_name, r.model, r.serial, r.ros_version, r.architecture, r.uptime,
	r.cpu_load, r.memory_total, r.memory_free, r.ports, r.stats, r.last_handshake_at, r.last_seen_at,
	r.first_online_at, r.last_error, r.created_at, r.isp_id::text`

func timePtr(t *time.Time) *Time {
	if t == nil {
		return nil
	}
	v := Time(*t)
	return &v
}

func scanRouter(row pgx.Row) (*routerOut, error) {
	o := &routerOut{}
	var down, hs, seen, first *time.Time
	var created time.Time
	var cpu *int16
	err := row.Scan(&o.ID, &o.Name, &o.Site, &o.Lat, &o.Lng, &o.County, &o.Subcounty, &o.Ward, &o.Tunnel, &o.WifiName,
		&o.Radios, &o.WifiError, &o.HotspotState, &o.HotspotNote, &o.PPPoEState, &o.PPPoENote, &o.Reach, &o.Mode,
		&o.Status, &o.Connection, &o.Enabled, &down, &o.VPNIP, &o.Host, &o.Identity, &o.Board, &o.Model, &o.Serial,
		&o.ROS, &o.Arch, &o.Uptime, &cpu, &o.MemTotal, &o.MemFree, &o.Ports, &o.Stats, &hs, &seen, &first,
		&o.LastError, &created, &o.isp)
	if cpu != nil {
		c := int(*cpu)
		o.CPU = &c
	}
	o.DownSince, o.LastHandshake, o.LastSeen, o.FirstOnline, o.Created = timePtr(down), timePtr(hs), timePtr(seen), timePtr(first), Time(created)
	return o, err
}

// routerOf is one of the ISP's routers, or a 404.
func (s *Server) routerOf(ctx context.Context, q pgx.Tx, isp, id string) (*routerOut, error) {
	if !isUUID(id) {
		return nil, invalid("path.router_id", "Input should be a valid UUID")
	}
	var row pgx.Row
	if q != nil {
		row = q.QueryRow(ctx, `SELECT `+routerCols+` FROM routers_router r WHERE r.isp_id = $1 AND r.id = $2 FOR UPDATE OF r`, isp, id)
	} else {
		row = s.DB.QueryRow(ctx, `SELECT `+routerCols+` FROM routers_router r WHERE r.isp_id = $1 AND r.id = $2`, isp, id)
	}
	o, err := scanRouter(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("Router not found.")
	}
	return o, err
}

// routerDetail adds what a blank Wi-Fi name means and the last 20 events.
func (s *Server) routerDetail(ctx context.Context, isp, id string) (*routerOut, error) {
	o, err := s.routerOf(ctx, nil, isp, id)
	if err != nil {
		return nil, err
	}
	var wifi, name string
	if err := s.DB.QueryRow(ctx, `SELECT wifi_name, name FROM tenancy_isp WHERE id = $1`, isp).Scan(&wifi, &name); err != nil {
		return nil, err
	}
	if wifi == "" {
		wifi = name
	}
	o.WifiDefault = routers.WifiName(wifi)
	rows, err := s.DB.Query(ctx, `SELECT kind, message, created_at FROM routers_routerevent WHERE router_id = $1
		ORDER BY created_at DESC LIMIT 20`, id)
	if err != nil {
		return nil, err
	}
	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (eventOut, error) {
		var e eventOut
		var at time.Time
		err := row.Scan(&e.Kind, &e.Message, &at)
		e.Created = Time(at)
		return e, err
	})
	if events == nil {
		events = []eventOut{}
	}
	o.Events = events
	return o, err
}

func (s *Server) listRouters(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	status, err := r.queryChoice("status", "", routerStatuses)
	if err != nil {
		return 0, nil, err
	}
	var enabled *bool
	if raw := r.URL.Query().Get("enabled"); raw != "" {
		b, ok := pyBool(raw)
		if !ok {
			return 0, nil, invalid("enabled", "Input should be a valid boolean, unable to interpret input")
		}
		enabled = &b
	}
	page, err := r.queryInt("page", 1, 1, math.MaxInt32)
	if err != nil {
		return 0, nil, err
	}
	size, err := r.queryInt("page_size", 50, 1, 100)
	if err != nil {
		return 0, nil, err
	}
	var term *string
	if q := r.URL.Query().Get("q"); q != "" {
		like := "%" + likeEscape(q) + "%"
		term = &like
	}
	ctx := r.Context()
	counts := map[string]int{}
	var total, disabled, pending, connecting, online, offline, failed int
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE enabled), count(*) FILTER (WHERE NOT enabled),
			count(*) FILTER (WHERE enabled AND status = 'pending'), count(*) FILTER (WHERE enabled AND status = 'connecting'),
			count(*) FILTER (WHERE enabled AND status = 'online'), count(*) FILTER (WHERE enabled AND status = 'offline'),
			count(*) FILTER (WHERE enabled AND status = 'error')
		FROM routers_router WHERE isp_id = $1`, t.ISP.ID).Scan(&total, &disabled, &pending, &connecting, &online, &offline, &failed); err != nil {
		return 0, nil, err
	}
	counts["total"], counts["disabled"], counts["pending"], counts["connecting"] = total, disabled, pending, connecting
	counts["online"], counts["offline"], counts["error"] = online, offline, failed

	const where = ` FROM routers_router r WHERE r.isp_id = $1 AND ($2::bool IS NULL OR r.enabled = $2)
		AND ($3 = '' OR r.status = $3) AND ($4::text IS NULL OR r.name ILIKE $4 OR r.site ILIKE $4 OR r.identity ILIKE $4)`
	var n int
	if err := s.DB.QueryRow(ctx, `SELECT count(*)`+where, t.ISP.ID, enabled, status, term).Scan(&n); err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT `+routerCols+where+` ORDER BY r.name, r.id LIMIT $5 OFFSET $6`,
		t.ISP.ID, enabled, status, term, size, (page-1)*size)
	if err != nil {
		return 0, nil, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*routerOut, error) { return scanRouter(row) })
	if err != nil {
		return 0, nil, err
	}
	if items == nil {
		items = []*routerOut{}
	}
	return 200, map[string]any{"items": items, "total": n, "page": page, "page_size": size, "counts": counts}, nil
}

func (s *Server) getRouter(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	o, err := s.routerDetail(r.Context(), t.ISP.ID, r.PathValue("id"))
	return 200, o, err
}

// ---- adding ------------------------------------------------------------------------------------------------------

type routerIn struct {
	Name       *string  `json:"name"`
	Site       *string  `json:"site"`
	Lat        *float64 `json:"latitude"`
	Lng        *float64 `json:"longitude"`
	Reach      *float64 `json:"reach_km"`
	Mode       *string  `json:"mode"`
	Connection *string  `json:"connection"`
	Host       *string  `json:"host"`
	APIPort    *int     `json:"api_port"`
	APIUser    *string  `json:"api_username"`
	APIPass    *string  `json:"api_password"`
}

func checkFloat(field string, v *float64, lo, hi float64) error {
	switch {
	case v == nil:
		return nil
	case *v < lo:
		return invalid(field, "Input should be greater than or equal to "+strconv.FormatFloat(lo, 'f', -1, 64))
	case *v > hi:
		return invalid(field, "Input should be less than or equal to "+strconv.FormatFloat(hi, 'f', -1, 64))
	}
	return nil
}

// checkPlace: a pin in Kenya (and a margin), and how far the router reaches.
func checkPlace(lat, lng, reach *float64) error {
	for _, err := range []error{checkFloat("latitude", lat, -5.5, 5.5), checkFloat("longitude", lng, 33.5, 42.5),
		checkFloat("reach_km", reach, 0.2, 30)} {
		if err != nil {
			return err
		}
	}
	return nil
}

func (in *routerIn) check() error {
	if err := checkText("name", in.Name, true, 2, 80); err != nil {
		return err
	}
	for _, c := range []struct {
		field string
		v     *string
		hi    int
	}{{"site", in.Site, 120}, {"host", in.Host, 255}, {"api_username", in.APIUser, 64}, {"api_password", in.APIPass, 128}} {
		if err := checkText(c.field, c.v, false, 0, c.hi); err != nil {
			return err
		}
	}
	if in.APIUser != nil && !apiUsername.MatchString(*in.APIUser) {
		return invalid("api_username", "String should match pattern '^[A-Za-z0-9_.-]*$'")
	}
	if err := checkPlace(in.Lat, in.Lng, in.Reach); err != nil {
		return err
	}
	if err := checkRange("api_port", in.APIPort, false, 1, 65535); err != nil {
		return err
	}
	if err := checkChoice("mode", in.Mode, routerModes); err != nil {
		return err
	}
	return checkChoice("connection", in.Connection, roles{"vpn": true, "direct": true, "demo": true})
}

func randomText(n int, alphabet string) string {
	out := make([]byte, n)
	max := big.NewInt(int64(len(alphabet)))
	for i := range out {
		k, err := rand.Int(rand.Reader, max)
		if err != nil {
			panic(err) // the system's random source failed: nothing secret can be made
		}
		out[i] = alphabet[k.Int64()]
	}
	return string(out)
}

// newOVPNPassword is what Django's secrets.token_urlsafe(18) with - and _ swapped out gave.
func newOVPNPassword() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return strings.NewReplacer("-", "x", "_", "y").Replace(base64.RawURLEncoding.EncodeToString(b))
}

func routerEvent(ctx context.Context, q execer, id, kind, message string) error {
	_, err := q.Exec(ctx, `INSERT INTO routers_routerevent (router_id, kind, message, created_at) VALUES ($1, $2, left($3, 255), now())`,
		id, kind, message)
	return err
}

// withinRouterLimit locks the ISP row (two concurrent adds can't both pass) and checks its plan's router limit.
func withinRouterLimit(ctx context.Context, q pgx.Tx, isp string) error {
	var limit *int
	var tier, code string
	if err := q.QueryRow(ctx, `SELECT t.max_routers, t.name, t.code FROM tenancy_isp i JOIN tenancy_tier t ON t.id = i.tier_id
		WHERE i.id = $1 FOR UPDATE OF i`, isp).Scan(&limit, &tier, &code); err != nil {
		return err
	}
	if limit == nil {
		return nil
	}
	var used int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM routers_router WHERE isp_id = $1`, isp).Scan(&used); err != nil {
		return err
	}
	if used+1 > *limit {
		return Fail(402, "tier_limit_reached", fmt.Sprintf("Your %s plan allows %d routers. Upgrade to add more.", tier, *limit)).
			With(map[string]any{"resource": "routers", "limit": *limit, "used": used, "tier": code})
	}
	return nil
}

func (s *Server) createRouter(r *Request) (int, any, error) {
	t, err := s.tenant(r, routerWriteRoles...)
	if err != nil {
		return 0, nil, err
	}
	var in routerIn
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if err := in.check(); err != nil {
		return 0, nil, err
	}
	conn := orDefault(in.Connection, "vpn")
	switch {
	case conn == "demo": // made only by the demo seed
		return 0, nil, Fail(400, "validation_error", "Pick how the router connects: secure tunnel or direct.").With(map[string]any{"field": "connection"})
	case conn == "direct" && !s.Cfg.AllowDirect:
		return 0, nil, Fail(400, "direct_disabled", "Direct connections are disabled on this server.")
	}
	name := strings.TrimSpace(*in.Name)
	taken := func() error {
		return conflict("router_name_taken", "You already have a router with this name.").With(map[string]any{"field": "name"})
	}
	ctx := r.Context()
	var exists bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM routers_router WHERE isp_id = $1 AND upper(name) = upper($2))`,
		t.ISP.ID, name).Scan(&exists); err != nil {
		return 0, nil, err
	}
	if exists {
		return 0, nil, taken()
	}

	status, user, host, port := "pending", "syltech-api", "", 8728
	var vpnKey, wgEnc, password string
	if conn == "vpn" {
		key, err := wgtypes.GeneratePrivateKey()
		if err != nil {
			return 0, nil, err
		}
		vpnKey = key.PublicKey().String()
		if wgEnc, err = s.Ring.Master.Encrypt(key.String()); err != nil {
			return 0, nil, err
		}
		password = randomText(28, routerPasswordChars)
	} else {
		status, host, password = "connecting", deref(in.Host), deref(in.APIPass)
		user = orDefault(in.APIUser, "")
		if user == "" {
			user = "admin"
		}
		if in.APIPort != nil {
			port = *in.APIPort
		}
	}
	passEnc, err := s.Ring.Master.Encrypt(password)
	if err != nil {
		return 0, nil, err
	}
	var lat, lng *float64
	reach := 3.0
	var area geo.Area
	if in.Lat != nil && in.Lng != nil {
		la, lo := round(*in.Lat, 5), round(*in.Lng, 5)
		lat, lng = &la, &lo
		area, _ = geo.Locate(la, lo)
		if in.Reach != nil {
			reach = round(*in.Reach, 1)
		}
	}
	var id string
	err = pgx.BeginFunc(ctx, s.DB, func(q pgx.Tx) error {
		if err := withinRouterLimit(ctx, q, t.ISP.ID); err != nil {
			return err
		}
		var vpnIP *string
		if conn == "vpn" {
			var n int64
			if err := q.QueryRow(ctx, `SELECT nextval('routers_vpn_host_seq')`).Scan(&n); err != nil {
				return err
			}
			p, err := netip.ParsePrefix(s.Cfg.Scripts.WGSubnet)
			if err != nil {
				return err
			}
			ip, err := routers.HostAddress(p, uint32(n))
			if err != nil {
				return err
			}
			vpnIP = &ip
		}
		err := q.QueryRow(ctx, `INSERT INTO routers_router (id, isp_id, created_at, updated_at, name, site, mode, status,
				connection, vpn_ip, wg_public_key, wg_private_key_enc, host, api_port, api_username, api_password_enc,
				identity, board_name, model, serial, ros_version, architecture, uptime, last_error, wg_endpoint, ports, stats,
				package_sync_error, packages_changed_at, package_profiles, latitude, longitude, reach_km, enabled, county,
				subcounty, ward, ovpn_password_enc, tunnel, radios, wifi_error, wifi_name, hotspot_note, hotspot_state,
				pppoe_note, pppoe_state, hotspot_target)
			VALUES (gen_random_uuid(), $1, now(), now(), $2, $3, $4, $5, $6, $7::inet, $8, $9, $10, $11, $12, $13,
				'', '', '', '', '', '', '', '', '', '[]', '{}', '', now(), '{}', $14, $15, $16, true, $17, $18, $19,
				'', 'wireguard', '[]', '', '', '', '', '', '', '')
			RETURNING id::text`,
			t.ISP.ID, name, strings.TrimSpace(deref(in.Site)), orDefault(in.Mode, "both"), status, conn, vpnIP, vpnKey, wgEnc,
			host, port, user, passEnc, lat, lng, reach, area.County, area.Subcounty, area.Ward).Scan(&id)
		if uniqueOn(err, "router_unique_name_per_isp") {
			return taken()
		}
		if err != nil {
			return err
		}
		if err := routerEvent(ctx, q, id, "created", "Router added to Syltech."); err != nil {
			return err
		}
		return s.auditIn(r, q, "router.created", &t.ISP.ID, "Router", id, name, map[string]any{"name": name, "connection": conn})
	})
	if err != nil {
		return 0, nil, err
	}
	if conn != "vpn" {
		s.verifyLater(id) // a tunnel router is checked once its tunnel comes up
	}
	if lat != nil {
		Forget("near")
	}
	o, err := s.routerDetail(ctx, t.ISP.ID, id)
	return 201, o, err
}

// verifyLater checks a router in the background (syld's router jobs; none in tests).
func (s *Server) verifyLater(id string) {
	if s.Routers == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		if _, err := s.Routers.Verify(ctx, id); err != nil {
			slog.Warn("verify failed", "router", id, "err", err)
		}
	}()
}

// ---- changing ----------------------------------------------------------------------------------------------------

func (s *Server) updateRouter(r *Request) (int, any, error) {
	t, err := s.tenant(r, routerWriteRoles...)
	if err != nil {
		return 0, nil, err
	}
	var raw map[string]json.RawMessage
	if err := r.decode(&raw); err != nil {
		return 0, nil, err
	}
	var in struct {
		Name    *string  `json:"name"`
		Site    *string  `json:"site"`
		Mode    *string  `json:"mode"`
		Lat     *float64 `json:"latitude"`
		Lng     *float64 `json:"longitude"`
		Reach   *float64 `json:"reach_km"`
		Enabled *bool    `json:"enabled"`
	}
	b, _ := json.Marshal(raw)
	if err := json.Unmarshal(b, &in); err != nil {
		return 0, nil, invalid("non_field", "Send valid JSON.")
	}
	if in.Name != nil {
		if err := checkText("name", in.Name, true, 2, 80); err != nil {
			return 0, nil, err
		}
	}
	if err := checkText("site", in.Site, false, 0, 120); err != nil {
		return 0, nil, err
	}
	if err := checkChoice("mode", in.Mode, routerModes); err != nil {
		return 0, nil, err
	}
	if err := checkPlace(in.Lat, in.Lng, in.Reach); err != nil {
		return 0, nil, err
	}
	_, hasLat := raw["latitude"]
	_, hasLng := raw["longitude"]
	ctx := r.Context()
	id := r.PathValue("id")
	moved, switched := false, false
	err = pgx.BeginFunc(ctx, s.DB, func(q pgx.Tx) error {
		o, err := s.routerOf(ctx, q, t.ISP.ID, id)
		if err != nil {
			return err
		}
		if in.Enabled != nil && *in.Enabled != o.Enabled {
			switched = true
			if err := s.setRouterEnabled(r, q, t, o, *in.Enabled); err != nil {
				return err
			}
		}
		changed := false
		if in.Name != nil {
			o.Name, changed = strings.TrimSpace(*in.Name), true
		}
		if in.Site != nil {
			o.Site, changed = strings.TrimSpace(*in.Site), true
		}
		if in.Mode != nil {
			o.Mode, changed = *in.Mode, true
		}
		if in.Reach != nil {
			o.Reach, changed, moved = *in.Reach, true, true
		}
		if hasLat || hasLng {
			changed, moved = true, true
			if hasLat {
				o.Lat = in.Lat
			}
			if hasLng {
				o.Lng = in.Lng
			}
			o.County, o.Subcounty, o.Ward = "", "", ""
			if o.Lat != nil && o.Lng != nil {
				if a, ok := geo.Locate(*o.Lat, *o.Lng); ok {
					o.County, o.Subcounty, o.Ward = a.County, a.Subcounty, a.Ward
				}
			}
		}
		if !changed {
			return nil
		}
		_, err = q.Exec(ctx, `UPDATE routers_router SET name = $2, site = $3, mode = $4, latitude = $5, longitude = $6,
			reach_km = $7, county = $8, subcounty = $9, ward = $10, updated_at = now() WHERE id = $1`,
			id, o.Name, o.Site, o.Mode, o.Lat, o.Lng, o.Reach, o.County, o.Subcounty, o.Ward)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	if moved || switched {
		Forget("near") // the maps and "internet near you" change
	}
	if switched {
		Forget("avail")
		if *in.Enabled {
			s.verifyLater(id)
		}
	}
	o, err := s.routerDetail(ctx, t.ISP.ID, id)
	return 200, o, err
}

// setRouterEnabled switches monitoring off for a router no longer in use (and back on). Off: no checks, no downtime
// records or alerts, and it leaves the dashboard and the public map.
func (s *Server) setRouterEnabled(r *Request, q pgx.Tx, t *Tenant, o *routerOut, on bool) error {
	ctx := r.Context()
	if _, err := q.Exec(ctx, `UPDATE routers_router SET enabled = $2 WHERE id = $1`, o.ID, on); err != nil {
		return err
	}
	kind, message, action := "enabled", "Monitoring switched on.", "router.enabled"
	if !on {
		kind, message, action = "disabled", "Switched off: no checks or alerts until it's switched on.", "router.disabled"
		if _, err := q.Exec(ctx, `UPDATE routers_routerincident SET ended_at = now(), note = 'Router switched off in Syltech'
			WHERE router_id = $1 AND ended_at IS NULL`, o.ID); err != nil {
			return err
		}
	}
	if err := routerEvent(ctx, q, o.ID, kind, message); err != nil {
		return err
	}
	return s.auditIn(r, q, action, &t.ISP.ID, "Router", o.ID, o.Name, map[string]any{"name": o.Name})
}

func (s *Server) deleteRouter(r *Request) (int, any, error) {
	t, err := s.tenant(r, "owner", "admin")
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.DB, func(q pgx.Tx) error {
		o, err := s.routerOf(ctx, q, t.ISP.ID, r.PathValue("id"))
		if err != nil {
			return err
		}
		if err := s.auditIn(r, q, "router.deleted", &t.ISP.ID, "Router", o.ID, o.Name, map[string]any{"name": o.Name}); err != nil {
			return err
		}
		// Postgres removes its events, samples and outages, and unlinks customers, tickets and speed tests. The
		// tunnel hubs drop its peer and OpenVPN login on their next pass.
		_, err = q.Exec(ctx, `DELETE FROM routers_router WHERE id = $1`, o.ID)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	Forget("near")
	Forget("avail")
	return 200, map[string]any{"ok": true, "queued": false}, nil
}

func (s *Server) setWifi(r *Request) (int, any, error) {
	t, err := s.tenant(r, routerWriteRoles...)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Name     *string `json:"name"`
		SwitchOn bool    `json:"switch_on"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if err := checkText("name", in.Name, false, 0, 64); err != nil {
		return 0, nil, err
	}
	name := ""
	if strings.TrimSpace(deref(in.Name)) != "" {
		name = routers.WifiName(*in.Name)
	}
	ctx := r.Context()
	id := r.PathValue("id")
	err = pgx.BeginFunc(ctx, s.DB, func(q pgx.Tx) error {
		o, err := s.routerOf(ctx, q, t.ISP.ID, id)
		if err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE routers_router SET wifi_name = $2, wifi_error = '' WHERE id = $1`, id, name); err != nil {
			return err
		}
		effective := name
		if effective == "" {
			if err := q.QueryRow(ctx, `SELECT COALESCE(NULLIF(wifi_name, ''), name) FROM tenancy_isp WHERE id = $1`, t.ISP.ID).Scan(&effective); err != nil {
				return err
			}
			effective = routers.WifiName(effective)
		}
		return s.auditIn(r, q, "router.wifi_changed", &t.ISP.ID, "Router", id, o.Name,
			map[string]any{"wifi_name": effective, "switch_on": in.SwitchOn})
	})
	if err != nil {
		return 0, nil, err
	}
	s.applyWifi(id, in.SwitchOn)
	o, err := s.routerDetail(ctx, t.ISP.ID, id)
	return 200, o, err
}

func (s *Server) applyWifi(id string, switchOn bool) {
	if s.Routers == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		if err := s.Routers.SetWifi(ctx, id, switchOn); err != nil {
			slog.Warn("wifi change failed", "router", id, "err", err)
		}
	}()
}

// wifiEverywhere: after the business Wi-Fi name changes, push it to every router that uses it.
func (s *Server) wifiEverywhere(r *Request) (int, any, error) {
	t, err := s.tenant(r, routerWriteRoles...)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	rows, err := s.DB.Query(ctx, `SELECT id::text FROM routers_router WHERE isp_id = $1 AND enabled AND wifi_name = ''
		AND connection <> 'demo' LIMIT 500`, t.ISP.ID)
	if err != nil {
		return 0, nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, nil, err
	}
	var wifi string
	if err := s.DB.QueryRow(ctx, `SELECT COALESCE(NULLIF(wifi_name, ''), name) FROM tenancy_isp WHERE id = $1`, t.ISP.ID).Scan(&wifi); err != nil {
		return 0, nil, err
	}
	for _, id := range ids {
		s.applyWifi(id, false)
	}
	if err := s.auditTarget(r, "router.wifi_changed", &t.ISP.ID, "ISP", t.ISP.ID, t.ISP.Name,
		map[string]any{"routers": len(ids), "wifi_name": wifi}); err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"ok": true, "queued": false}, nil
}

// retrySetup sets up (or retries) the hotspot or the PPPoE server: marking it pending is all it takes, syld's
// setup loop starts it within seconds.
func (s *Server) retrySetup(kind string) handler {
	set := `UPDATE routers_router SET hotspot_state = 'pending', hotspot_note = '' WHERE id = $1`
	action := "router.hotspot_setup"
	if kind == "pppoe" {
		set = `UPDATE routers_router SET pppoe_state = 'pending', pppoe_note = '' WHERE id = $1`
		action = "router.pppoe_setup"
	}
	return func(r *Request) (int, any, error) {
		t, err := s.tenant(r, routerWriteRoles...)
		if err != nil {
			return 0, nil, err
		}
		ctx := r.Context()
		id := r.PathValue("id")
		err = pgx.BeginFunc(ctx, s.DB, func(q pgx.Tx) error {
			o, err := s.routerOf(ctx, q, t.ISP.ID, id)
			if err != nil {
				return err
			}
			if _, err := q.Exec(ctx, set, id); err != nil {
				return err
			}
			return s.auditIn(r, q, action, &t.ISP.ID, "Router", id, o.Name, nil)
		})
		if err != nil {
			return 0, nil, err
		}
		o, err := s.routerDetail(ctx, t.ISP.ID, id)
		return 200, o, err
	}
}

func (s *Server) checkRouter(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	o, err := s.routerOf(r.Context(), nil, t.ISP.ID, r.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	s.verifyLater(o.ID)
	return 200, map[string]any{"ok": true, "queued": true}, nil
}

// rotateRouter replaces the WireGuard keys and the API password (and the OpenVPN login): the ISP pastes the new
// script. The hub drops the old peer on its next pass.
func (s *Server) rotateRouter(r *Request) (int, any, error) {
	t, err := s.tenant(r, "owner", "admin")
	if err != nil {
		return 0, nil, err
	}
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		return 0, nil, err
	}
	m := s.Ring.Master
	wgEnc, err := m.Encrypt(key.String())
	if err != nil {
		return 0, nil, err
	}
	passEnc, err := m.Encrypt(randomText(28, routerPasswordChars))
	if err != nil {
		return 0, nil, err
	}
	ovpnEnc, err := m.Encrypt(newOVPNPassword())
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	id := r.PathValue("id")
	err = pgx.BeginFunc(ctx, s.DB, func(q pgx.Tx) error {
		o, err := s.routerOf(ctx, q, t.ISP.ID, id)
		if err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE routers_router SET wg_public_key = $2, wg_private_key_enc = $3, api_password_enc = $4,
				ovpn_password_enc = CASE WHEN tunnel = 'openvpn' THEN $5 ELSE ovpn_password_enc END,
				status = 'pending', last_handshake_at = NULL, updated_at = now() WHERE id = $1`,
			id, key.PublicKey().String(), wgEnc, passEnc, ovpnEnc); err != nil {
			return err
		}
		if err := routerEvent(ctx, q, id, "rotated", "Credentials replaced. Paste the new setup script."); err != nil {
			return err
		}
		return s.auditIn(r, q, "router.credentials_rotated", &t.ISP.ID, "Router", id, o.Name, nil)
	})
	if err != nil {
		return 0, nil, err
	}
	o, err := s.routerDetail(ctx, t.ISP.ID, id)
	return 200, o, err
}

// ---- setup scripts -----------------------------------------------------------------------------------------------

type scriptRow struct {
	routers.ScriptRouter
	tunnel, passEnc, wgEnc, ovpnEnc, isp, name string
}

func (s *Server) scriptRouter(ctx context.Context, q pgx.Tx, where string, args ...any) (*scriptRow, error) {
	x := &scriptRow{}
	var ip *string
	err := q.QueryRow(ctx, `SELECT id::text, name, host(vpn_ip), api_username, api_port, api_password_enc, wg_private_key_enc,
		ovpn_password_enc, tunnel, isp_id::text FROM routers_router WHERE connection = 'vpn' AND `+where+` FOR UPDATE`, args...).
		Scan(&x.ID, &x.Name, &ip, &x.APIUser, &x.APIPort, &x.passEnc, &x.wgEnc, &x.ovpnEnc, &x.tunnel, &x.isp)
	if err != nil {
		return nil, err
	}
	x.name = x.Name
	if ip != nil {
		x.VPNIP = *ip
	}
	return x, nil
}

// useTunnel moves a router to WireGuard or OpenVPN, keeping its host number (the hubs follow on their next pass).
func (s *Server) useTunnel(ctx context.Context, q pgx.Tx, x *scriptRow, tunnel string) error {
	if x.tunnel == tunnel && x.VPNIP != "" && (tunnel != "openvpn" || x.ovpnEnc != "") {
		return nil
	}
	to, other := s.Cfg.Scripts.WGSubnet, s.Cfg.Scripts.OVPNSubnet
	if tunnel == "openvpn" {
		to, other = other, to
	}
	ip, err := routers.AddressOn(to, other, x.VPNIP)
	if err != nil {
		return err
	}
	if tunnel == "openvpn" && x.ovpnEnc == "" {
		if x.ovpnEnc, err = s.Ring.Master.Encrypt(newOVPNPassword()); err != nil {
			return err
		}
	}
	if _, err := q.Exec(ctx, `UPDATE routers_router SET tunnel = $2, vpn_ip = $3::inet, ovpn_password_enc = $4, updated_at = now()
		WHERE id = $1`, x.ID, tunnel, ip, x.ovpnEnc); err != nil {
		return err
	}
	x.tunnel, x.VPNIP = tunnel, ip
	return routerEvent(ctx, q, x.ID, "tunnel", "Using "+tunnelLabels[tunnel]+".")
}

// render opens the router's secrets and fills its RouterOS 6 or 7 script.
func (s *Server) render(ctx context.Context, q pgx.Tx, x *scriptRow, six bool) (string, error) {
	m := s.Ring.Master
	var err error
	if x.APIPassword, err = m.Decrypt(x.passEnc); err != nil {
		return "", err
	}
	if six {
		if x.OVPNPassword, err = m.Decrypt(x.ovpnEnc); err != nil {
			return "", err
		}
		return s.Cfg.Scripts.RouterOS6(ctx, q, x.ScriptRouter)
	}
	if x.WGPrivateKey, err = m.Decrypt(x.wgEnc); err != nil {
		return "", err
	}
	return s.Cfg.Scripts.RouterOS7(ctx, q, x.ScriptRouter)
}

// setupToken is the starter's private link: it names the router and stops working after a week, or once its
// credentials are replaced (Django's TimestampSigner, so links already copied keep working).
func (s *Server) setupToken(id, passEnc string) string {
	fp := sha256.Sum256([]byte(passEnc))
	value := id + "." + hex.EncodeToString(fp[:])[:12] + ":" + b62encode(time.Now().Unix())
	return value + ":" + s.signature(setupSalt, value)
}

// setupTokenRouter: the router id a link names, if the link is genuine, recent and its fingerprint still matches.
func (s *Server) setupTokenRouter(token string) (id, fp string, ok bool) {
	if len(token) > 300 {
		return "", "", false
	}
	i := strings.LastIndexByte(token, ':')
	if i < 0 {
		return "", "", false
	}
	value, sig := token[:i], token[i+1:]
	if sig != s.signature(setupSalt, value) {
		return "", "", false
	}
	j := strings.LastIndexByte(value, ':')
	if j < 0 {
		return "", "", false
	}
	ts, good := b62decode(value[j+1:])
	if !good || time.Since(time.Unix(ts, 0)) > setupMaxAge {
		return "", "", false
	}
	id, fp, _ = strings.Cut(value[:j], ".")
	return id, fp, isUUID(id)
}

func (s *Server) setupScript(r *Request) (int, any, error) {
	t, err := s.tenant(r, routerWriteRoles...)
	if err != nil {
		return 0, nil, err
	}
	version, err := r.queryChoice("version", "auto", roles{"auto": true, "7": true, "6": true})
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	id := r.PathValue("id")
	var out map[string]any
	err = pgx.BeginFunc(ctx, s.DB, func(q pgx.Tx) error {
		o, err := s.routerOf(ctx, q, t.ISP.ID, id)
		if err != nil {
			return err
		}
		if o.Connection != "vpn" {
			return notFound("Direct routers don't use a setup script.")
		}
		x, err := s.scriptRouter(ctx, q, `id = $1`, id)
		if err != nil {
			return err
		}
		var text string
		if version == "auto" {
			base := strings.TrimRight(s.Cfg.SetupBase, "/")
			text, err = routers.Starter(ctx, q, x.name, base+"/api/v1/routers/setup/"+s.setupToken(id, x.passEnc)+"/")
		} else {
			tunnel := "wireguard"
			if version == "6" {
				tunnel = "openvpn"
			}
			if err = s.useTunnel(ctx, q, x, tunnel); err == nil {
				text, err = s.render(ctx, q, x, version == "6")
			}
		}
		if err != nil {
			return err
		}
		out = map[string]any{"script": text, "endpoint": s.Cfg.Scripts.Endpoint, "vpn_ip": x.VPNIP, "version": version,
			"tunnel": x.tunnel, "check": routers.CheckCommand(), "check_v6": routers.CheckCommandV6()}
		return nil
	})
	return 200, out, err
}

// setupDownload is what the one-paste starter downloads: the setup for the router's RouterOS major version.
// Rate-limited, and every download is audited.
func (s *Server) setupDownload(r *Request) (int, any, error) {
	if err := r.limit("router-setup", r.ip, 20, 10*time.Minute); err != nil {
		return 0, nil, err
	}
	expired := plainText{Status: 404, Body: ":put \"Syltech: this setup link has expired. Copy the script again from the router page.\"\n"}
	major, isRsc := strings.CutSuffix(r.PathValue("file"), ".rsc")
	n, err := strconv.Atoi(major)
	id, fp, ok := s.setupTokenRouter(r.PathValue("token"))
	if !isRsc || err != nil || n < 0 || !ok {
		return 200, expired, nil
	}
	ctx := r.Context()
	var text, tunnel string
	err = pgx.BeginFunc(ctx, s.DB, func(q pgx.Tx) error {
		x, err := s.scriptRouter(ctx, q, `id = $1`, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return errExpired
		}
		if err != nil {
			return err
		}
		sum := sha256.Sum256([]byte(x.passEnc))
		if hex.EncodeToString(sum[:])[:12] != fp {
			return errExpired
		}
		six := n <= 6
		want := "wireguard"
		if six {
			want = "openvpn"
		}
		if err := s.useTunnel(ctx, q, x, want); err != nil {
			return err
		}
		if text, err = s.render(ctx, q, x, six); err != nil {
			return err
		}
		tunnel = x.tunnel
		return s.auditIn(r, q, "router.setup_downloaded", &x.isp, "Router", x.ID, x.name, map[string]any{"routeros": major, "tunnel": tunnel})
	})
	if errors.Is(err, errExpired) {
		return 200, expired, nil
	}
	if err != nil {
		return 0, nil, err
	}
	return 200, plainText{Status: 200, Body: text}, nil
}

var errExpired = errors.New("setup link expired")

// plainText is a text/plain answer (router scripts).
type plainText struct {
	Status int
	Body   string
}

func writePlain(w http.ResponseWriter, p plainText) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(p.Status)
	_, _ = w.Write([]byte(p.Body))
}

// ---- charts ------------------------------------------------------------------------------------------------------

type sampleOut struct {
	At          Time  `json:"at"`
	Clients     int64 `json:"clients"`
	PPPoE       int64 `json:"pppoe"`
	Hotspot     int64 `json:"hotspot"`
	DHCP        int64 `json:"dhcp"`
	Wireless    int64 `json:"wireless"`
	Connections int64 `json:"connections"`
	Rx          int64 `json:"rx_bps"`
	Tx          int64 `json:"tx_bps"`
	Errors      int64 `json:"errors_delta"`
	CPU         *int  `json:"cpu_load"`
}

const maxPoints = 180

// routerSamples: trend data for the router's charts, oldest first, at most 180 points (evenly thinned).
func (s *Server) routerSamples(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	hours, err := r.queryInt("hours", 6, 1, 48)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	o, err := s.routerOf(ctx, nil, t.ISP.ID, r.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT at, clients, pppoe, hotspot, dhcp, wireless, connections, rx_bps, tx_bps,
		errors_delta, cpu_load FROM routers_routersample WHERE router_id = $1 AND at >= now() - make_interval(hours => $2)
		ORDER BY at LIMIT 2940`, o.ID, hours)
	if err != nil {
		return 0, nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (sampleOut, error) {
		var x sampleOut
		var at time.Time
		var cpu *int16
		err := row.Scan(&at, &x.Clients, &x.PPPoE, &x.Hotspot, &x.DHCP, &x.Wireless, &x.Connections, &x.Rx, &x.Tx, &x.Errors, &cpu)
		x.At = Time(at)
		if cpu != nil {
			c := int(*cpu)
			x.CPU = &c
		}
		return x, err
	})
	if err != nil {
		return 0, nil, err
	}
	if len(all) > maxPoints {
		step := float64(len(all)) / maxPoints
		thin := make([]sampleOut, 0, maxPoints)
		for i := range maxPoints - 1 {
			thin = append(thin, all[int(float64(i)*step)])
		}
		all = append(thin, all[len(all)-1])
	}
	if all == nil {
		all = []sampleOut{}
	}
	return 200, all, nil
}

func (s *Server) routerReliability(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	days, err := r.queryInt("days", 30, 1, 90)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	o, err := s.routerOf(ctx, nil, t.ISP.ID, r.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	days = period(days)
	key := fmt.Sprintf("r:%d:%s:%d", availVersion.Load(), o.ID, days)
	if v, ok := availCache.get(key); ok {
		return 200, v, nil
	}
	v, err := s.reliability(ctx, t.ISP.ID, o, days)
	if err == nil {
		availCache.set(key, v, time.Minute)
	}
	return 200, v, err
}

// ---- maps --------------------------------------------------------------------------------------------------------

type mapArea struct {
	Name      string `json:"name"`
	Routers   int    `json:"routers"`
	Online    int    `json:"online"`
	Down      int    `json:"down"`
	Setup     int    `json:"setup"`
	ISPs      int    `json:"isps"`
	Customers int    `json:"customers"`
}

type mapPin struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Site   string  `json:"site"`
	County string  `json:"county"`
	Ward   string  `json:"ward"`
	Status string  `json:"status"`
	Lat    float64 `json:"latitude"`
	Lng    float64 `json:"longitude"`
	Reach  float64 `json:"reach_km"`
	State  string  `json:"state"`
	ISP    *string `json:"isp,omitempty"`
}

type mapHome struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	Ward string  `json:"ward"`
	Lat  float64 `json:"latitude"`
	Lng  float64 `json:"longitude"`
}

// areaMap is what the ISP and platform maps show: per-county totals (per ward inside a county), each located router
// as a pin and, for an ISP, its located customers. isp nil = every ISP's routers (demo routers left out).
func (s *Server) areaMap(ctx context.Context, isp *string, county string) (any, error) {
	scope := "platform:"
	if isp != nil {
		scope = "isp:" + *isp + ":"
	}
	key := fmt.Sprintf("%d:%s%s", nearVersion.Load(), scope, county)
	if v, ok := mapCache.get(key); ok {
		return v, nil
	}
	level := "county"
	if county != "" {
		level = "ward"
	}
	// One of two fixed column names, chosen here, never from the request.
	group := `county`
	if level == "ward" {
		group = `ward`
	}
	const routerScope = ` FROM routers_router r WHERE ($1::uuid IS NULL OR r.isp_id = $1)
		AND ($1::uuid IS NOT NULL OR r.connection <> 'demo') AND ($2 = '' OR r.county = $2)`
	rows, err := s.DB.Query(ctx, `SELECT r.`+group+`, count(*) FILTER (WHERE r.enabled),
			count(*) FILTER (WHERE r.enabled AND r.status = 'online'),
			count(*) FILTER (WHERE r.enabled AND r.status IN ('offline', 'error')),
			count(*) FILTER (WHERE r.enabled AND r.status IN ('pending', 'connecting')), count(DISTINCT r.isp_id)`+
		routerScope+` AND r.`+group+` <> '' GROUP BY 1 ORDER BY 2 DESC, 1`, isp, county)
	if err != nil {
		return nil, err
	}
	areas, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*mapArea, error) {
		a := &mapArea{}
		return a, row.Scan(&a.Name, &a.Routers, &a.Online, &a.Down, &a.Setup, &a.ISPs)
	})
	if err != nil {
		return nil, err
	}
	homes := []mapHome{}
	if isp != nil {
		byName := map[string]*mapArea{}
		for _, a := range areas {
			byName[a.Name] = a
		}
		rows, err := s.DB.Query(ctx, `SELECT `+group+`, count(*) FROM subscribers_subscriber WHERE isp_id = $1
			AND ($2 = '' OR county = $2) AND `+group+` <> '' GROUP BY 1 ORDER BY 1`, isp, county)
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
			a := byName[name]
			if a == nil {
				a = &mapArea{Name: name}
				areas = append(areas, a)
			}
			a.Customers = n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		rows, err = s.DB.Query(ctx, `SELECT id::text, COALESCE(NULLIF(full_name, ''), username), ward, latitude::float8,
			longitude::float8 FROM subscribers_subscriber WHERE isp_id = $1 AND ($2 = '' OR county = $2)
			AND latitude IS NOT NULL ORDER BY created_at DESC LIMIT 3000`, isp, county)
		if err != nil {
			return nil, err
		}
		homes, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (mapHome, error) {
			var h mapHome
			return h, row.Scan(&h.ID, &h.Name, &h.Ward, &h.Lat, &h.Lng)
		})
		if err != nil {
			return nil, err
		}
		if homes == nil {
			homes = []mapHome{}
		}
	}
	rows, err = s.DB.Query(ctx, `SELECT r.id::text, r.name, r.site, r.county, r.ward, r.status, r.enabled, r.latitude::float8,
		r.longitude::float8, r.reach_km::float8, i.name`+strings.Replace(routerScope, "FROM routers_router r",
		"FROM routers_router r JOIN tenancy_isp i ON i.id = r.isp_id", 1)+` AND r.latitude IS NOT NULL ORDER BY r.name LIMIT 5000`, isp, county)
	if err != nil {
		return nil, err
	}
	pins, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (mapPin, error) {
		var p mapPin
		var on bool
		var ispName string
		err := row.Scan(&p.ID, &p.Name, &p.Site, &p.County, &p.Ward, &p.Status, &on, &p.Lat, &p.Lng, &p.Reach, &ispName)
		switch {
		case !on:
			p.State = "off"
		case p.Status == "online":
			p.State = "online"
		case p.Status == "offline" || p.Status == "error":
			p.State = "down"
		default:
			p.State = "setup"
		}
		if isp == nil {
			p.ISP = &ispName
		}
		return p, err
	})
	if err != nil {
		return nil, err
	}
	if pins == nil {
		pins = []mapPin{}
	}
	if areas == nil {
		areas = []*mapArea{}
	}
	var unlocated int
	if err := s.DB.QueryRow(ctx, `SELECT count(*)`+routerScope+` AND r.latitude IS NULL`, isp, county).Scan(&unlocated); err != nil {
		return nil, err
	}
	out := map[string]any{"level": level, "county": county, "areas": areas, "routers": pins, "customers": homes,
		"unlocated_routers": unlocated}
	mapCache.set(key, out, 30*time.Second)
	return out, nil
}

func (s *Server) mapCounty(r *Request) (string, error) {
	c := r.URL.Query().Get("county")
	return c, checkText("county", &c, false, 0, 40)
}

func (s *Server) routersMap(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	county, err := s.mapCounty(r)
	if err != nil {
		return 0, nil, err
	}
	v, err := s.areaMap(r.Context(), &t.ISP.ID, county)
	return 200, v, err
}

func (s *Server) networkMap(r *Request) (int, any, error) {
	county, err := s.mapCounty(r)
	if err != nil {
		return 0, nil, err
	}
	v, err := s.areaMap(r.Context(), nil, county)
	return 200, v, err
}

// ---- Platform → Network ------------------------------------------------------------------------------------------

var networkCounts = newCache[map[string]int](1)

// network: every ISP's routers, the ones down first (longest down first). Counts are one grouped query, cached 30 s.
func (s *Server) networkList(r *Request) (int, any, error) {
	status, err := r.queryChoice("status", "all", roles{"all": true, "down": true, "online": true, "setup": true, "off": true})
	if err != nil {
		return 0, nil, err
	}
	qv := r.URL.Query()
	term, county, ward := qv.Get("q"), qv.Get("county"), qv.Get("ward")
	for _, c := range []struct {
		f  string
		v  *string
		hi int
	}{{"q", &term, 80}, {"county", &county, 40}, {"ward", &ward, 60}} {
		if err := checkText(c.f, c.v, false, 0, c.hi); err != nil {
			return 0, nil, err
		}
	}
	page, err := r.queryInt("page", 1, 1, 10000)
	if err != nil {
		return 0, nil, err
	}
	size, err := r.queryInt("page_size", 50, 10, 100)
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	counts, ok := networkCounts.get("c")
	if !ok {
		var total, off, online, down, setup, ispsDown int
		if err := s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE NOT enabled),
				count(*) FILTER (WHERE enabled AND status = 'online'), count(*) FILTER (WHERE enabled AND status IN ('offline', 'error')),
				count(*) FILTER (WHERE enabled AND status IN ('pending', 'connecting')),
				count(DISTINCT isp_id) FILTER (WHERE enabled AND status IN ('offline', 'error'))
			FROM routers_router WHERE connection <> 'demo'`).Scan(&total, &off, &online, &down, &setup, &ispsDown); err != nil {
			return 0, nil, err
		}
		counts = map[string]int{"total": total, "off": off, "online": online, "down": down, "setup": setup, "isps_down": ispsDown}
		networkCounts.set("c", counts, 30*time.Second)
	}
	var like *string
	if t := strings.TrimSpace(term); t != "" {
		l := "%" + likeEscape(t) + "%"
		like = &l
	}
	const where = ` FROM routers_router r JOIN tenancy_isp i ON i.id = r.isp_id WHERE r.connection <> 'demo'
		AND CASE $1 WHEN 'down' THEN r.enabled AND r.status IN ('offline', 'error') WHEN 'online' THEN r.enabled AND r.status = 'online'
			WHEN 'setup' THEN r.enabled AND r.status IN ('pending', 'connecting') WHEN 'off' THEN NOT r.enabled ELSE true END
		AND ($2 = '' OR r.county = $2) AND ($3 = '' OR r.ward = $3)
		AND ($4::text IS NULL OR r.name ILIKE $4 OR r.site ILIKE $4 OR i.name ILIKE $4)`
	var total int
	if err := s.DB.QueryRow(ctx, `SELECT count(*)`+where, status, county, ward, like).Scan(&total); err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT * FROM (SELECT r.id::text, r.name, r.site, r.county, r.ward, r.status, r.enabled, r.model,
			r.ros_version, r.last_seen_at, (SELECT x.started_at FROM routers_routerincident x WHERE x.router_id = r.id
			AND x.ended_at IS NULL LIMIT 1) AS down_since, i.name AS isp, i.slug`+where+`) n
		ORDER BY down_since NULLS LAST, isp, name LIMIT $5 OFFSET $6`, status, county, ward, like, size, (page-1)*size)
	if err != nil {
		return 0, nil, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) {
		var id, name, site, c, w, st, model, ros, isp, slug string
		var on bool
		var seen, down *time.Time
		err := row.Scan(&id, &name, &site, &c, &w, &st, &on, &model, &ros, &seen, &down, &isp, &slug)
		return map[string]any{"id": id, "name": name, "site": site, "county": c, "ward": w, "status": st, "enabled": on,
			"model": model, "ros_version": ros, "last_seen_at": timePtr(seen), "down_since": timePtr(down), "isp": isp,
			"isp_slug": slug}, err
	})
	if err != nil {
		return 0, nil, err
	}
	if items == nil {
		items = []map[string]any{}
	}
	return 200, map[string]any{"counts": counts, "total": total, "page": page, "page_size": size, "items": items}, nil
}

// ---- Platform → Settings → Router setup ----------------------------------------------------------------------------

// placeholders keeps the order they were written in.
type placeholders [][2]string

func (p placeholders) MarshalJSON() ([]byte, error) {
	var b strings.Builder
	b.WriteByte('{')
	for i, kv := range p {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(kv[0])
		v, _ := json.Marshal(kv[1])
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}

func templateSpec(r *Request) (*routers.TemplateSpec, error) {
	spec := routers.Spec(r.PathValue("key"))
	if spec == nil {
		return nil, notFound("No such template.")
	}
	return spec, nil
}

func (s *Server) templateOut(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, spec *routers.TemplateSpec) (map[string]any, error) {
	var body, by string
	var at *time.Time
	err := q.QueryRow(ctx, `SELECT t.body, t.updated_at, COALESCE(NULLIF(u.full_name, ''), u.email, '')
		FROM routers_setuptemplate t LEFT JOIN accounts_user u ON u.id = t.updated_by_id WHERE t.key = $1`, spec.Key).Scan(&body, &at, &by)
	saved := err == nil
	if errors.Is(err, pgx.ErrNoRows) {
		body, err = spec.Default, nil
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"key": spec.Key, "title": spec.Title, "help": spec.Help, "body": body,
		"is_default": !saved || body == spec.Default, "placeholders": placeholders(spec.Placeholders),
		"required": spec.Required, "updated_at": timePtr(at), "updated_by": by}, nil
}

func (s *Server) setupTemplates(r *Request) (int, any, error) {
	out := make([]map[string]any, 0, len(routers.Templates))
	for i := range routers.Templates {
		t, err := s.templateOut(r.Context(), s.DB, &routers.Templates[i])
		if err != nil {
			return 0, nil, err
		}
		out = append(out, t)
	}
	return 200, out, nil
}

func templateBody(r *Request) (body, note string, err error) {
	var in struct {
		Body *string `json:"body"`
		Note *string `json:"note"`
	}
	if err := r.decode(&in); err != nil {
		return "", "", err
	}
	if in.Body == nil { // Django names no field when the whole body is missing
		return "", "", invalid("non_field", "Field required")
	}
	if err := checkText("body", in.Body, true, 0, routers.TemplateMaxLength); err != nil {
		return "", "", err
	}
	if err := checkText("note", in.Note, false, 0, 200); err != nil {
		return "", "", err
	}
	return *in.Body, strings.TrimSpace(deref(in.Note)), nil
}

func (s *Server) previewTemplate(r *Request) (int, any, error) {
	spec, err := templateSpec(r)
	if err != nil {
		return 0, nil, err
	}
	body, _, err := templateBody(r)
	if err != nil {
		return 0, nil, err
	}
	if msg := spec.Validate(body); msg != "" {
		return 200, map[string]any{"ok": false, "error": msg}, nil
	}
	text, err := routers.Preview(body)
	if err != nil {
		return 200, map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return 200, map[string]any{"ok": true, "text": text}, nil
}

func (s *Server) storeTemplate(r *Request, spec *routers.TemplateSpec, body, note string) (int, any, error) {
	if msg := spec.Validate(body); msg != "" {
		return 0, nil, Fail(400, "invalid_template", msg)
	}
	ctx := r.Context()
	var out map[string]any
	err := pgx.BeginFunc(ctx, s.DB, func(q pgx.Tx) error {
		if _, err := q.Exec(ctx, `INSERT INTO routers_setuptemplate (key, body, updated_at, updated_by_id) VALUES ($1, $2, now(), $3)
			ON CONFLICT (key) DO UPDATE SET body = EXCLUDED.body, updated_at = now(), updated_by_id = EXCLUDED.updated_by_id`,
			spec.Key, body, r.User.ID); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `INSERT INTO routers_setuptemplateversion (key, body, note, saved_at, saved_by_id)
			VALUES ($1, $2, $3, now(), $4)`, spec.Key, body, note, r.User.ID); err != nil {
			return err
		}
		if err := s.auditIn(r, q, "platform.router_setup_changed", nil, "", "", "", map[string]any{"template": spec.Key, "note": note}); err != nil {
			return err
		}
		var err error
		out, err = s.templateOut(ctx, q, spec)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	routers.ForgetTemplate(spec.Key) // the next script anywhere uses it
	return 200, out, nil
}

func (s *Server) saveTemplate(r *Request) (int, any, error) {
	spec, err := templateSpec(r)
	if err != nil {
		return 0, nil, err
	}
	body, note, err := templateBody(r)
	if err != nil {
		return 0, nil, err
	}
	return s.storeTemplate(r, spec, body, note)
}

func (s *Server) resetTemplate(r *Request) (int, any, error) {
	spec, err := templateSpec(r)
	if err != nil {
		return 0, nil, err
	}
	return s.storeTemplate(r, spec, spec.Default, "Reset to the default")
}

func (s *Server) templateHistory(r *Request) (int, any, error) {
	spec, err := templateSpec(r)
	if err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(r.Context(), `SELECT v.id, v.saved_at, v.note, v.body, COALESCE(NULLIF(u.full_name, ''), u.email, '')
		FROM routers_setuptemplateversion v LEFT JOIN accounts_user u ON u.id = v.saved_by_id WHERE v.key = $1
		ORDER BY v.saved_at DESC, v.id DESC LIMIT 50`, spec.Key)
	if err != nil {
		return 0, nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) {
		var id int64
		var at time.Time
		var note, body, by string
		err := row.Scan(&id, &at, &note, &body, &by)
		return map[string]any{"id": id, "saved_at": Time(at), "note": note, "body": body, "saved_by": by}, err
	})
	if out == nil {
		out = []map[string]any{}
	}
	return 200, out, err
}

func (s *Server) restoreTemplate(r *Request) (int, any, error) {
	spec := routers.Spec(r.PathValue("key"))
	n, err := strconv.ParseInt(r.PathValue("version"), 10, 64)
	if err != nil {
		return 0, nil, invalid("path.version_id", "Input should be a valid integer, unable to parse string as an integer")
	}
	var body string
	var at time.Time
	if spec != nil {
		err = s.DB.QueryRow(r.Context(), `SELECT body, saved_at FROM routers_setuptemplateversion WHERE key = $1 AND id = $2`,
			spec.Key, n).Scan(&body, &at)
	}
	if spec == nil || errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, notFound("No such version.")
	}
	if err != nil {
		return 0, nil, err
	}
	return s.storeTemplate(r, spec, body, "Restored the version from "+at.UTC().Format("02 Jan 2006 15:04"))
}
