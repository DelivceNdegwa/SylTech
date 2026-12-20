package api

// The ISP's own business (apps/tenancy/api.py, ISP side): the plans and tariff shown at sign-up, the business
// profile and what it pays (/isp/current), the QR codes customers scan, the setup steps and "can customers find
// you?". Counting is done by Postgres in a fixed number of queries; money is whole cents (billing).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"rsc.io/qr"

	"syltech/internal/billing"
	"syltech/internal/payments"
	"syltech/internal/routers"
)

var (
	addonNames = []string{"sms", "vouchers", "reports", "team"}
	paidAddons = []string{"sms", "team"}
)

func (s *Server) ispRoutes() {
	s.handle("GET /tiers", public, s.publicTiers)
	s.handle("GET /tariff", public, s.publicTariff)
	s.handle("GET /isp/current", ispAuth, s.currentISP)
	s.handle("PATCH /isp/current", ispAuth, s.updateCurrentISP)
	s.handle("GET /isp/qr", ispAuth, s.ispQR)
	s.handle("GET /isp/setup", ispAuth, s.mySetup)
	s.handle("GET /isp/listing", ispAuth, s.myListing)
}

// ---- plans and the tariff -------------------------------------------------------------------------------------

type tierOut struct {
	ID              int64           `json:"id"`
	Code            string          `json:"code"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	Price           string          `json:"price_monthly"`
	Currency        string          `json:"currency"`
	TrialDays       *int            `json:"trial_days"`
	MaxRouters      *int            `json:"max_routers"`
	MaxSubscribers  *int            `json:"max_subscribers"`
	MaxStaff        *int            `json:"max_staff"`
	Features        json.RawMessage `json:"features"`
	IsDefaultSignup bool            `json:"is_default_signup"`
	IsPublic        bool            `json:"is_public"`
	IsActive        bool            `json:"is_active"`
	SortOrder       int             `json:"sort_order"`
}

const tierCols = `t.id, t.code, t.name, t.description, t.price_monthly::text, t.currency, t.trial_days, t.max_routers,
	t.max_subscribers, t.max_staff, t.features, t.is_default_signup, t.is_public, t.is_active, t.sort_order`

func scanTier(row pgx.Row) (*tierOut, error) {
	t := &tierOut{}
	err := row.Scan(&t.ID, &t.Code, &t.Name, &t.Description, &t.Price, &t.Currency, &t.TrialDays, &t.MaxRouters,
		&t.MaxSubscribers, &t.MaxStaff, &t.Features, &t.IsDefaultSignup, &t.IsPublic, &t.IsActive, &t.SortOrder)
	return t, err
}

// tiers lists plans in Django's order (sort order, then price). where is a constant.
func (s *Server) tiers(ctx context.Context, where string) ([]*tierOut, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+tierCols+` FROM tenancy_tier t `+where+` ORDER BY t.sort_order, t.price_monthly, t.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*tierOut{}
	for rows.Next() {
		t, err := scanTier(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Server) publicTiers(r *Request) (int, any, error) {
	out, err := s.tiers(r.Context(), `WHERE t.is_active AND t.is_public`)
	return 200, out, err
}

type bandOut struct {
	Start  int    `json:"start"`
	UpTo   *int   `json:"up_to"`
	Fee    string `json:"monthly_fee"`
	PerSub string `json:"per_subscriber"`
	Cur    string `json:"currency"`
}

func toBand(b *billing.Band) *bandOut {
	if b == nil {
		return nil
	}
	return &bandOut{Start: b.Start, UpTo: b.UpTo, Fee: billing.Numeric(b.Fee), PerSub: billing.Numeric(b.PerSub), Cur: b.Currency}
}

func (s *Server) tariffOut(ctx context.Context) (billing.Tariffs, map[string][]*bandOut, error) {
	t, err := billing.LoadTariffs(ctx, s.DB)
	if err != nil {
		return nil, nil, err
	}
	out := map[string][]*bandOut{}
	for _, kind := range []string{"pppoe", "hotspot"} {
		out[kind] = []*bandOut{}
		for i := range t[kind] {
			out[kind] = append(out[kind], toBand(&t[kind][i]))
		}
	}
	return t, out, nil
}

func (s *Server) publicTariff(r *Request) (int, any, error) {
	_, out, err := s.tariffOut(r.Context())
	return 200, out, err
}

// decimalOrZero: Django adds fees starting from Decimal(0), so nothing to pay reads "0", not "0.00".
func decimalOrZero(cents int64, any bool) string {
	if !any {
		return "0"
	}
	return billing.Numeric(cents)
}

// activeCounts: active customers by type, the tariff's definition (PPPoE not expired and not switched off; a
// hotspot device that bought something in the last 30 days), for any number of ISPs in one query.
func (s *Server) activeCounts(ctx context.Context, ids []string) (map[string]map[string]int, error) {
	out := map[string]map[string]int{}
	for _, id := range ids {
		out[id] = map[string]int{"pppoe": 0, "hotspot": 0}
	}
	rows, err := s.DB.Query(ctx, `SELECT s.isp_id::text, s.kind, count(*) FROM subscribers_subscriber s
		WHERE s.isp_id = ANY($1::uuid[]) AND ((s.kind = 'pppoe' AND s.expires_at > now() AND NOT s.is_disabled)
			OR (s.kind = 'hotspot' AND EXISTS (SELECT 1 FROM subscribers_subscription u WHERE u.subscriber_id = s.id
				AND u.starts_at >= now() - interval '30 days'))) GROUP BY 1, 2`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var isp, kind string
		var n int
		if err := rows.Scan(&isp, &kind, &n); err != nil {
			return nil, err
		}
		if out[isp] != nil {
			out[isp][kind] = n
		}
	}
	return out, rows.Err()
}

func billOut(counts map[string]int, t billing.Tariffs) (map[string]any, int64) {
	pppoe, hotspot, total, currency := billing.Bill(counts, t)
	part := func(l billing.Line) map[string]any {
		return map[string]any{"subscribers": l.Count, "band": toBand(l.Band), "fee": decimalOrZero(l.Fee, l.Band != nil)}
	}
	return map[string]any{"subscribers": pppoe.Count + hotspot.Count, "pppoe": part(pppoe), "hotspot": part(hotspot),
		"monthly_fee": decimalOrZero(total, pppoe.Band != nil || hotspot.Band != nil), "currency": currency}, total
}

// ---- the business profile -----------------------------------------------------------------------------------

type ispProfile struct {
	ID, Name, Slug, Email, Phone, WifiName, Status string
	Addons                                         json.RawMessage
	TierID                                         int64
	TierStarted, Created                           time.Time
	TierExpires, TrialEnds, PaidAt                 *time.Time
}

const ispProfileCols = `i.id::text, i.name, i.slug, i.email, i.phone, i.wifi_name, i.status, COALESCE(i.addons, '{}'), i.tier_id,
	i.tier_started_at, i.created_at, i.tier_expires_at, i.trial_ends_at, i.paid_at`

func scanProfile(row pgx.Row) (*ispProfile, error) {
	p := &ispProfile{}
	err := row.Scan(&p.ID, &p.Name, &p.Slug, &p.Email, &p.Phone, &p.WifiName, &p.Status, &p.Addons, &p.TierID,
		&p.TierStarted, &p.Created, &p.TierExpires, &p.TrialEnds, &p.PaidAt)
	return p, err
}

func (p *ispProfile) trialOver() bool {
	return p.PaidAt == nil && p.TrialEnds != nil && !p.TrialEnds.After(time.Now())
}

func addonFlags(raw json.RawMessage) map[string]bool {
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	out := map[string]bool{}
	for _, a := range addonNames {
		out[a] = truthy(m[a])
	}
	return out
}

func (s *Server) addonPrices(ctx context.Context) (map[string]any, error) {
	team, teamCur, sms, smsCur := "0.00", "KES", "0.00", "KES"
	if err := s.DB.QueryRow(ctx, `SELECT
		COALESCE((SELECT staff_monthly_fee::text FROM billing_addonpricing WHERE id = 1), '0.00'),
		COALESCE((SELECT currency FROM billing_addonpricing WHERE id = 1), 'KES'),
		COALESCE((SELECT fee_per_unit::text FROM sms_pricing WHERE id = 1), '0.00'),
		COALESCE((SELECT currency FROM sms_pricing WHERE id = 1), 'KES')`).Scan(&team, &teamCur, &sms, &smsCur); err != nil {
		return nil, err
	}
	return map[string]any{
		"team": map[string]string{"rate": team, "currency": teamCur, "unit": "per staff member per month", "note": "The owner is free."},
		"sms": map[string]string{"rate": sms, "currency": smsCur, "unit": "per SMS unit sent to customers",
			"note": "Alerts to you and test messages are free."},
	}, nil
}

func (s *Server) currentOut(ctx context.Context, t *Tenant) (map[string]any, error) {
	p, err := scanProfile(s.DB.QueryRow(ctx, `SELECT `+ispProfileCols+` FROM tenancy_isp i WHERE i.id = $1`, t.ISP.ID))
	if err != nil {
		return nil, err
	}
	tier, err := scanTier(s.DB.QueryRow(ctx, `SELECT `+tierCols+` FROM tenancy_tier t WHERE t.id = $1`, p.TierID))
	if err != nil {
		return nil, err
	}
	var routerCount, subs, staff int
	if err := s.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM routers_router WHERE isp_id = $1),
		(SELECT count(*) FROM subscribers_subscriber s WHERE s.isp_id = $1 AND ((s.kind = 'pppoe' AND s.expires_at > now() AND NOT s.is_disabled)
			OR (s.kind = 'hotspot' AND EXISTS (SELECT 1 FROM subscribers_subscription u WHERE u.subscriber_id = s.id
				AND u.starts_at >= now() - interval '30 days')))),
		(SELECT count(*) FROM tenancy_membership WHERE isp_id = $1 AND is_active)`, p.ID).Scan(&routerCount, &subs, &staff); err != nil {
		return nil, err
	}
	tables, err := billing.LoadTariffs(ctx, s.DB)
	if err != nil {
		return nil, err
	}
	counts, err := s.activeCounts(ctx, []string{p.ID})
	if err != nil {
		return nil, err
	}
	bill, _ := billOut(counts[p.ID], tables)
	tests := []map[string]any{}
	for _, g := range gateways {
		m, err := payments.Mode(ctx, s.DB, s.Cfg.Debug, g)
		if err != nil {
			return nil, err
		}
		if m.Test() {
			tests = append(tests, map[string]any{"gateway": g, "charge": m.Charge() / 100})
		}
	}
	acc := access(ispSections, t.Role)
	if t.Role == owner {
		for _, sec := range ispSections {
			acc[sec.name] = "write"
		}
	}
	prices, err := s.addonPrices(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id": p.ID, "name": p.Name, "slug": p.Slug, "email": p.Email, "phone": p.Phone, "wifi_name": p.WifiName,
		"status": p.Status, "role": t.Role, "tier": tier, "tier_started_at": Time(p.TierStarted),
		"tier_expires_at": timePtr(p.TierExpires), "created_at": Time(p.Created),
		"trial":  map[string]any{"ends_at": timePtr(p.TrialEnds), "paid": p.PaidAt != nil, "over": p.trialOver()},
		"addons": addonFlags(p.Addons),
		"usage": map[string]any{"routers": map[string]any{"used": routerCount, "limit": tier.MaxRouters},
			"subscribers": map[string]any{"used": subs, "limit": tier.MaxSubscribers},
			"staff":       map[string]any{"used": staff, "limit": tier.MaxStaff}},
		"billing": bill, "test_payments": tests, "access": acc, "addon_prices": prices,
	}, nil
}

func (s *Server) currentISP(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	out, err := s.currentOut(r.Context(), t)
	return 200, out, err
}

type profileIn struct {
	Name    *string         `json:"name"`
	Email   *string         `json:"email"`
	Phone   *string         `json:"phone"`
	Addons  json.RawMessage `json:"addons"`
	Wifi    *string         `json:"wifi_name"`
	Accept  json.RawMessage `json:"accept_charges"`
	addons  map[string]bool
	accepts []string
}

// check validates as pydantic does (every bad field at once); null means "leave it as it is".
func (in *profileIn) check() error {
	f := map[string]string{}
	if in.Name != nil {
		if e := required("name", *in.Name, 2, 120); e != nil {
			f["name"] = e.Message
		} else if v := strings.Join(strings.Fields(*in.Name), " "); len([]rune(v)) < 2 {
			f["name"] = "Value error, Enter at least 2 characters."
		} else {
			*in.Name = v
		}
	}
	if in.Email != nil {
		if a, e := email("email", *in.Email); e != nil || reservedDomain(a) {
			f["email"] = "value is not a valid email address"
		} else {
			// as pydantic writes it: the name before @ as typed, the domain in lower case
			v := strings.TrimSpace(*in.Email)
			at := strings.LastIndexByte(v, '@')
			*in.Email = v[:at+1] + strings.ToLower(v[at+1:])
		}
	}
	if in.Phone != nil {
		if p, ok := normalizePhone(*in.Phone); ok {
			*in.Phone = p
		} else {
			f["phone"] = "Value error, Enter a valid " + phoneHelp + "."
		}
	}
	if len(in.Addons) > 0 && string(in.Addons) != "null" {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(in.Addons, &raw); err != nil {
			f["addons"] = "Input should be a valid dictionary"
		} else {
			in.addons = map[string]bool{}
			for k, v := range raw {
				var b bool
				if !contains(addonNames, k) {
					f["addons."+k+".[key]"] = "Input should be " + quoteList(addonNames)
				} else if err := json.Unmarshal(v, &b); err != nil {
					f["addons."+k] = "Input should be a valid boolean"
				} else {
					in.addons[k] = b
				}
			}
		}
	}
	if in.Wifi != nil && len([]rune(*in.Wifi)) > 64 {
		f["wifi_name"] = "String should have at most 64 characters"
	}
	if len(in.Accept) > 0 && string(in.Accept) != "null" {
		var list []string
		if err := json.Unmarshal(in.Accept, &list); err != nil {
			f["accept_charges"] = "Input should be a valid list"
		} else if len(list) > 2 {
			f["accept_charges"] = "List should have at most 2 items after validation, not " + strconv.Itoa(len(list))
		} else {
			for i, a := range list {
				if !contains(paidAddons, a) {
					f["accept_charges."+strconv.Itoa(i)] = "Input should be " + quoteList(paidAddons)
				}
			}
			in.accepts = list
		}
	}
	if len(f) > 0 {
		return fieldErrors(f, "name", "email", "phone", "addons", "wifi_name", "accept_charges")
	}
	return nil
}

func (s *Server) updateCurrentISP(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	var in profileIn
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if err := in.check(); err != nil {
		return 0, nil, err
	}
	if t.Role != owner && t.Role != admin {
		return 0, nil, Fail(403, "permission_denied", "Only the owner or an admin can change the business profile.")
	}
	ctx := r.Context()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx)
	p, err := scanProfile(tx.QueryRow(ctx, `SELECT `+ispProfileCols+` FROM tenancy_isp i WHERE i.id = $1 FOR UPDATE`, t.ISP.ID))
	if err != nil {
		return 0, nil, err
	}
	var storedAddons map[string]any
	_ = json.Unmarshal(p.Addons, &storedAddons)
	if storedAddons == nil {
		storedAddons = map[string]any{}
	}
	type change struct{ from, to any }
	changed := map[string]change{}
	order := []string{}
	note := func(k string, from, to any) {
		if !reflect.DeepEqual(from, to) {
			changed[k] = change{from, to}
			order = append(order, k)
		}
	}
	if in.Name != nil {
		note("name", p.Name, *in.Name)
	}
	if in.Email != nil {
		note("email", p.Email, *in.Email)
	}
	if in.Phone != nil {
		note("phone", p.Phone, *in.Phone)
	}
	var switchedOn []string
	var newAddons map[string]any
	if in.addons != nil { // only the extras sent are switched
		was := addonFlags(p.Addons)
		newAddons = map[string]any{}
		for _, a := range addonNames {
			v := was[a]
			if x, ok := in.addons[a]; ok {
				v = x
			}
			newAddons[a] = v
		}
		var missing []string
		for _, a := range paidAddons {
			if newAddons[a] == true && !was[a] {
				switchedOn = append(switchedOn, a)
				if !contains(in.accepts, a) {
					missing = append(missing, a)
				}
			}
		}
		if len(missing) > 0 { // billed add-ons need an explicit yes to the rate (the dashboard asks first)
			all, err := s.addonPrices(ctx)
			if err != nil {
				return 0, nil, err
			}
			prices := map[string]any{}
			for _, a := range missing {
				prices[a] = all[a]
			}
			return 0, nil, Fail(400, "confirm_charges", "Confirm the charges to switch this on.").
				With(map[string]any{"addons": missing, "prices": prices})
		}
		note("addons", storedAddons, newAddons)
	}
	if in.Wifi != nil {
		w := ""
		if strings.TrimSpace(*in.Wifi) != "" {
			w = routers.WifiName(*in.Wifi)
		}
		note("wifi_name", p.WifiName, w)
	}
	if len(changed) > 0 {
		get := func(k string, cur any) any {
			if c, ok := changed[k]; ok {
				return c.to
			}
			return cur
		}
		if _, err := tx.Exec(ctx, `UPDATE tenancy_isp SET name = $2, email = $3, phone = $4, addons = $5, wifi_name = $6, updated_at = now()
			WHERE id = $1`, p.ID, get("name", p.Name), get("email", p.Email), get("phone", p.Phone), get("addons", storedAddons),
			get("wifi_name", p.WifiName)); err != nil {
			return 0, nil, err
		}
		payload := map[string]any{}
		for _, k := range order {
			payload[k] = map[string]any{"from": changed[k].from, "to": changed[k].to}
		}
		name := get("name", p.Name).(string)
		if err := s.auditIn(r, tx, "isp.profile_updated", &p.ID, "ISP", p.ID, name, payload); err != nil {
			return 0, nil, err
		}
		if len(switchedOn) > 0 { // the rate they agreed to, on record
			all, err := s.addonPrices(ctx)
			if err != nil {
				return 0, nil, err
			}
			agreed := map[string]any{}
			for _, a := range switchedOn {
				agreed[a] = all[a]
			}
			if err := s.auditIn(r, tx, "isp.charges_accepted", &p.ID, "ISP", p.ID, name, agreed); err != nil {
				return 0, nil, err
			}
		}
		if _, ok := changed["addons"]; ok && truthy(storedAddons["team"]) && newAddons["team"] == false {
			// Team switched off: staff lose access (and stop being billed); the owner stays
			if _, err := tx.Exec(ctx, `UPDATE tenancy_membership SET is_active = false, updated_at = now()
				WHERE isp_id = $1 AND is_active AND role <> 'owner'`, p.ID); err != nil {
				return 0, nil, err
			}
		}
		// the hotspot page shows the name, the Wi-Fi name and vouchers: refresh it when this commits
		if _, err := tx.Exec(ctx, `SELECT pg_notify('syld_forget', $1)`, "portal:"+p.Slug); err != nil {
			return 0, nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, nil, err
	}
	if len(changed) > 0 {
		Forget("portal:" + p.Slug)
		if in.addons != nil {
			r.Ten = nil // re-read: the add-ons decide what the caller may open
		}
	}
	out, err := s.currentOut(ctx, t)
	return 200, out, err
}

// ---- QR codes -----------------------------------------------------------------------------------------------

// wifiQR is the Wi-Fi joining format with its escapes: an open network that joins by itself.
func wifiQR(ssid string) string {
	var b strings.Builder
	for _, ch := range ssid {
		if strings.ContainsRune(`\;,:"`, ch) {
			b.WriteByte('\\')
		}
		b.WriteRune(ch)
	}
	return "WIFI:T:nopass;S:" + b.String() + ";;"
}

func qrSVG(c *qr.Code, scale, border int) []byte {
	n := (c.Size + 2*border) * scale
	var b bytes.Buffer
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d"><rect width="100%%" height="100%%" fill="#fff"/><path fill="#000" d="`, n, n, n, n)
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.Black(x, y) {
				fmt.Fprintf(&b, "M%d %dh%dv%dh-%dz", (x+border)*scale, (y+border)*scale, scale, scale, scale)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.Bytes()
}

func qrPNG(c *qr.Code, scale, border int) ([]byte, error) {
	n := (c.Size + 2*border) * scale
	img := image.NewPaletted(image.Rect(0, 0, n, n), color.Palette{color.White, color.Black})
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.Black(x, y) {
				for dy := 0; dy < scale; dy++ {
					for dx := 0; dx < scale; dx++ {
						img.SetColorIndex((x+border)*scale+dx, (y+border)*scale+dy, 1)
					}
				}
			}
		}
	}
	var b bytes.Buffer
	err := png.Encode(&b, img)
	return b.Bytes(), err
}

type picture struct {
	Type, Download string
	Data           []byte
}

func (s *Server) ispQR(r *Request) (int, any, error) {
	target, err := r.queryChoice("target", "packages", set("packages", "wifi"))
	if err != nil {
		return 0, nil, err
	}
	format, err := r.queryChoice("fmt", "svg", set("svg", "png"))
	if err != nil {
		return 0, nil, err
	}
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	var data string
	if target == "wifi" {
		var wifi string
		if err := s.DB.QueryRow(r.Context(), `SELECT COALESCE(NULLIF(wifi_name, ''), name) FROM tenancy_isp WHERE id = $1`, t.ISP.ID).Scan(&wifi); err != nil {
			return 0, nil, err
		}
		data = wifiQR(routers.WifiName(wifi))
	} else {
		data = strings.TrimRight(s.Cfg.SiteURL, "/") + "/portal/" + t.ISP.Slug + "?from=qr"
	}
	code, err := qr.Encode(data, qr.M)
	if err != nil {
		return 0, nil, err
	}
	p := picture{Type: "image/svg+xml"}
	if format == "png" {
		p.Type = "image/png"
		if p.Data, err = qrPNG(code, 12, 3); err != nil {
			return 0, nil, err
		}
	} else {
		p.Data = qrSVG(code, 10, 3)
	}
	if r.queryBool("download") {
		p.Download = t.ISP.Slug + "-" + target + "-qr." + format
	}
	return 200, p, nil
}

// ---- setup steps and the public listing ---------------------------------------------------------------------

type check struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Done  bool   `json:"done"`
}

func (s *Server) setupProgress(ctx context.Context, ispID, slug, status string, ownerJoined bool) (map[string]any, error) {
	var added, connected, anyHotspot, hotspotReady, hasPackages bool
	if err := s.DB.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM routers_router WHERE isp_id = $1 AND enabled),
		EXISTS (SELECT 1 FROM routers_router WHERE isp_id = $1 AND enabled AND status IN ('online', 'offline')),
		EXISTS (SELECT 1 FROM routers_router WHERE isp_id = $1 AND enabled AND mode <> 'pppoe'),
		EXISTS (SELECT 1 FROM routers_router WHERE isp_id = $1 AND enabled AND mode <> 'pppoe' AND hotspot_state IN ('ready', 'skipped')),
		EXISTS (SELECT 1 FROM packages_package WHERE isp_id = $1 AND is_active)`, ispID).
		Scan(&added, &connected, &anyHotspot, &hotspotReady, &hasPackages); err != nil {
		return nil, err
	}
	setup, err := payments.ConfigOf(ctx, s.DB, &ispID)
	if err != nil {
		return nil, err
	}
	ways := setup.Ways()
	vis, err := s.listingStatus(ctx, ispID, slug, status)
	if err != nil {
		return nil, err
	}
	routerChecks := []check{{"router_added", "Router added", added},
		{"router_online", "Router connected to Syltech (setup script pasted)", connected}}
	if !added || anyHotspot {
		routerChecks = append(routerChecks, check{"hotspot", "Hotspot set up on the router", hotspotReady})
	}
	type stage struct {
		key, title string
		checks     []check
	}
	stages := []stage{
		{"business", "Business", []check{{"account", "Business account created", true}, {"joined", "Owner has signed in", ownerJoined}}},
		{"router", "Router", routerChecks},
		{"payments", "Payments", []check{{"payments", "Customers can pay (M-Pesa prompt or till/paybill)", setup.Prompt() || setup.DirectReady()}}},
		{"packages", "Packages", []check{{"packages", "At least one package to sell", hasPackages}}},
		{"live", "Go live", []check{{"listed", "Customers can find them on Syltech's map", vis["listed"].(bool)}}},
	}
	out := []map[string]any{}
	var current any
	done := 0
	for _, st := range stages {
		ok := true
		for _, c := range st.checks {
			ok = ok && c.Done
		}
		if ok {
			done++
		} else if current == nil {
			current = st.key
		}
		out = append(out, map[string]any{"key": st.key, "title": st.title, "checks": st.checks, "done": ok})
	}
	rows, err := s.DB.Query(ctx, `SELECT id::text, name, status, mode, hotspot_state FROM routers_router WHERE isp_id = $1 AND enabled
		ORDER BY created_at LIMIT 20`, ispID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rs := []map[string]string{}
	for rows.Next() {
		var id, name, st, mode, hs string
		if err := rows.Scan(&id, &name, &st, &mode, &hs); err != nil {
			return nil, err
		}
		rs = append(rs, map[string]string{"id": id, "name": name, "status": st, "mode": mode, "hotspot_state": hs})
	}
	return map[string]any{"stages": out, "current": current, "done": done, "total": len(stages), "complete": current == nil,
		"ways": ways, "listing": vis["checks"], "routers": rs}, rows.Err()
}

func (s *Server) mySetup(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	var pw string
	if err := s.DB.QueryRow(r.Context(), `SELECT u.password FROM tenancy_isp i JOIN accounts_user u ON u.id = i.owner_id WHERE i.id = $1`,
		t.ISP.ID).Scan(&pw); err != nil {
		return 0, nil, err
	}
	out, err := s.setupProgress(r.Context(), t.ISP.ID, t.ISP.Slug, t.ISP.Status, usable(pw))
	return 200, out, err
}

var listingShort = map[string]string{
	"active":   "your Syltech account isn't active",
	"router":   "no router is switched on",
	"pin":      "no router has its location pinned",
	"payments": "payments aren't connected with a live account",
	"online":   "no router is online right now",
}

type listingCheck struct {
	Key   string `json:"key"`
	OK    bool   `json:"ok"`
	Label string `json:"label"`
	Href  string `json:"href"`
}

// listingStatus: why an ISP is or isn't shown to customers ("Can customers find you?").
func (s *Server) listingStatus(ctx context.Context, ispID, slug, status string) (map[string]any, error) {
	dir, err := s.directorySettings(ctx)
	if err != nil {
		return nil, err
	}
	unhealthyOK, withoutPayments := dir[0], dir[1]
	var any_, pinned, online bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM routers_router WHERE isp_id = $1 AND enabled),
		EXISTS (SELECT 1 FROM routers_router WHERE isp_id = $1 AND enabled AND latitude IS NOT NULL),
		EXISTS (SELECT 1 FROM routers_router WHERE isp_id = $1 AND enabled AND status = 'online')`, ispID).Scan(&any_, &pinned, &online); err != nil {
		return nil, err
	}
	setup, err := payments.ConfigOf(ctx, s.DB, &ispID)
	if err != nil {
		return nil, err
	}
	mode, err := payments.Mode(ctx, s.DB, s.Cfg.Debug, setup.Gateway)
	if err != nil {
		return nil, err
	}
	liveNeeded := !s.Cfg.Debug && !mode.Test()
	takes, env := false, ""
	if setup.Gateway == "kopokopo" {
		if setup.K2 != nil {
			takes, env = setup.K2.Ready, setup.K2.Environment
		}
	} else if setup.Mpesa != nil {
		takes, env = setup.Mpesa.Ready || setup.Mpesa.Direct, setup.Mpesa.Environment
	}
	payLabel := "Payments are connected"
	if liveNeeded {
		payLabel += " with a live (production) account; sandbox keys count only while Syltech's payments are in test mode"
	}
	checks := []listingCheck{
		{"active", status == "active", "Your Syltech account is active", "/settings/billing"},
		{"router", any_, "At least one router is switched on", "/routers"},
		{"pin", pinned, "A router has its location pinned (customers search by where they are)", "/routers"},
		{"payments", withoutPayments || (takes && (!liveNeeded || env == "production")), payLabel, "/settings/payments"},
	}
	if !unhealthyOK {
		checks = append(checks, listingCheck{"online", online, "At least one router is online right now", "/routers"})
	}
	listed := true
	var todo *listingCheck
	for i := range checks {
		if !checks[i].OK {
			listed = false
			if todo == nil {
				todo = &checks[i]
			}
		}
	}
	rows, err := s.DB.Query(ctx, `SELECT id::text, name, enabled, latitude IS NOT NULL, status FROM routers_router WHERE isp_id = $1
		ORDER BY name LIMIT 500`, ispID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	per := []map[string]any{}
	visible := 0
	for rows.Next() {
		var id, name, st string
		var enabled, hasPin bool
		if err := rows.Scan(&id, &name, &enabled, &hasPin, &st); err != nil {
			return nil, err
		}
		reason := ""
		switch {
		case !enabled:
			reason = "Switched off"
		case !hasPin:
			reason = "No location pinned"
		case !unhealthyOK && st != "online":
			reason = "Offline right now: it shows again when it's back"
		case !listed:
			short, ok := listingShort[todo.Key]
			if !ok {
				short = todo.Label
			}
			if todo.Key == "payments" && !liveNeeded {
				short = "payments aren't connected"
			}
			reason = "Your account isn't listed yet: " + short
		}
		if reason == "" {
			visible++
		}
		per = append(per, map[string]any{"id": id, "name": name, "visible": reason == "", "reason": reason})
	}
	return map[string]any{"listed": listed, "checks": checks, "portal": "/portal/" + slug, "routers": per,
		"visible_routers": visible}, rows.Err()
}

func (s *Server) myListing(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	out, err := s.listingStatus(r.Context(), t.ISP.ID, t.ISP.Slug, t.ISP.Status)
	return 200, out, err
}
