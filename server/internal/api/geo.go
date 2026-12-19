package api

// Places for the maps (apps/geo/api.py): search ("Gachororo"), what's at a pin, and county and ward outlines.
// Search and reverse lookups go to Photon (OpenStreetMap data) through this server, so browsers never talk to it:
// answers are cached a day, limited to Kenya, and rate-limited per person. Only the typed text or the pin's
// coordinates are sent, never who asked. County, sub-county and ward always come from the offline map.

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"syltech/internal/geo"
)

const (
	photon    = "https://photon.komoot.io"
	kenyaBBox = "33.9,-4.8,41.95,5.1"
)

var placeTypes = map[string]bool{"locality": true, "district": true, "city": true, "town": true, "village": true,
	"suburb": true, "neighbourhood": true, "county": true, "state": true}

var photonClient = &http.Client{Timeout: 6 * time.Second}

type placeOut struct {
	Name      string  `json:"name"`
	Detail    string  `json:"detail"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	County    string  `json:"county"`
	Subcounty string  `json:"subcounty"`
	Ward      string  `json:"ward"`
}

func withArea(p placeOut) placeOut {
	if a, ok := geo.Locate(p.Latitude, p.Longitude); ok {
		p.County, p.Subcounty, p.Ward = a.County, a.Subcounty, a.Ward
	}
	return p
}

var errPlaces = func() *Error {
	return Fail(503, "places_unavailable", "Place search isn't answering right now. Tap the map or use your location instead.")
}

type photonFeature struct {
	Properties map[string]any `json:"properties"`
	Geometry   struct {
		Coordinates []float64 `json:"coordinates"`
	} `json:"geometry"`
}

func askPhoton(ctx context.Context, path string, params url.Values) ([]photonFeature, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", photon+path+"?"+params.Encode(), nil)
	req.Header.Set("User-Agent", "Syltech/1.0 (ISP management)")
	resp, err := photonClient.Do(req)
	if err != nil {
		return nil, errPlaces()
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, errPlaces()
	}
	var body struct {
		Features []photonFeature `json:"features"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return nil, errPlaces()
	}
	return body.Features, nil
}

func prop(p map[string]any, k string) string { s, _ := p[k].(string); return s }

func round(v float64, places int) float64 {
	f := math.Pow(10, float64(places))
	return math.Round(v*f) / f
}

var (
	searches = newCache[[]placeOut](5000)
	pins     = newCache[placeOut](20000)
)

// PlacesFor: places in Kenya matching text, cached a day (the dashboard and the public site share it).
func PlacesFor(ctx context.Context, text string) ([]placeOut, error) {
	q := strings.Join(strings.Fields(text), " ")
	if r := []rune(q); len(r) > 80 {
		q = string(r[:80])
	}
	sum := sha1.Sum([]byte(strings.ToLower(q)))
	key := hex.EncodeToString(sum[:])
	if hit, ok := searches.get(key); ok {
		return hit, nil
	}
	feats, err := askPhoton(ctx, "/api/", url.Values{"q": {q}, "bbox": {kenyaBBox}, "limit": {"8"}, "lang": {"en"}})
	if err != nil {
		return nil, err
	}
	out := []placeOut{}
	seen := map[[2]string]bool{}
	for _, f := range feats {
		p := f.Properties
		if len(f.Geometry.Coordinates) < 2 {
			continue
		}
		lng, lat := f.Geometry.Coordinates[0], f.Geometry.Coordinates[1]
		name := prop(p, "name")
		if name == "" {
			name = prop(p, "street")
		}
		first := prop(p, "district")
		if first == "" {
			first = prop(p, "locality")
		}
		last := prop(p, "county")
		if last == "" {
			last = prop(p, "state")
		}
		var parts []string
		for _, x := range []string{first, prop(p, "city"), last} {
			if x != "" && x != name && !contains(parts, x) {
				parts = append(parts, x)
			}
		}
		detail := strings.Join(parts, ", ")
		cc := prop(p, "countrycode")
		if name == "" || seen[[2]string{name, detail}] || (cc != "" && cc != "KE") {
			continue
		}
		seen[[2]string{name, detail}] = true
		out = append(out, withArea(placeOut{Name: name, Detail: detail, Latitude: round(lat, 5), Longitude: round(lng, 5)}))
		if len(out) == 6 {
			break
		}
	}
	searches.set(key, out, 24*time.Hour)
	return out, nil
}

func (s *Server) geoRoutes() {
	s.handle("GET /geo/search", anyAuth, func(r *Request) (int, any, error) {
		q := r.URL.Query().Get("q")
		if n := len([]rune(q)); n < 2 {
			return 0, nil, invalid("q", "String should have at least 2 characters")
		} else if n > 80 {
			return 0, nil, invalid("q", "String should have at most 80 characters")
		}
		if err := r.limit("geo", r.User.ID, 60, time.Minute); err != nil {
			return 0, nil, err
		}
		out, err := PlacesFor(r.Context(), q)
		return 200, out, err
	})
	s.handle("GET /geo/reverse", anyAuth, s.reversePlace)
	s.handle("GET /geo/counties", anyAuth, func(r *Request) (int, any, error) { return 200, geo.Counties(), nil })
	s.handle("GET /geo/counties.geojson", anyAuth, func(r *Request) (int, any, error) {
		return 200, rawGeoJSON(geo.CountiesGeoJSON()), nil
	})
	s.handle("GET /geo/counties/{county}/wards.geojson", anyAuth, func(r *Request) (int, any, error) {
		b := geo.WardsGeoJSON(r.PathValue("county"))
		if b == nil {
			return 0, nil, Fail(404, "not_found", "No such county.")
		}
		return 200, rawGeoJSON(b), nil
	})
}

func (s *Server) reversePlace(r *Request) (int, any, error) {
	lat, err1 := strconv.ParseFloat(r.URL.Query().Get("lat"), 64)
	lng, err2 := strconv.ParseFloat(r.URL.Query().Get("lng"), 64)
	switch {
	case err1 != nil || math.IsNaN(lat):
		return 0, nil, invalid("lat", "Input should be a valid number")
	case err2 != nil || math.IsNaN(lng):
		return 0, nil, invalid("lng", "Input should be a valid number")
	case lat < -5.5 || lat > 5.5:
		return 0, nil, invalid("lat", "Input should be between -5.5 and 5.5")
	case lng < 33.5 || lng > 42.5:
		return 0, nil, invalid("lng", "Input should be between 33.5 and 42.5")
	}
	rlat, rlng := round(lat, 4), round(lng, 4) // ~11 m: nearby pins share an answer
	key := fmt.Sprintf("%v:%v", rlat, rlng)
	if hit, ok := pins.get(key); ok {
		return 200, hit, nil
	}
	if err := r.limit("geo", r.User.ID, 60, time.Minute); err != nil {
		return 0, nil, err
	}
	area, _ := geo.Locate(rlat, rlng)
	name := ""
	if feats, err := askPhoton(r.Context(), "/reverse", url.Values{"lat": {fmt.Sprint(rlat)}, "lon": {fmt.Sprint(rlng)},
		"limit": {"5"}, "radius": {"2"}, "lang": {"en"}}); err == nil { // offline, the ward is still useful
		for _, f := range feats {
			p := f.Properties
			if placeTypes[prop(p, "type")] {
				name = prop(p, "name")
			}
			if name == "" {
				name = prop(p, "locality")
			}
			if name == "" {
				name = prop(p, "district")
			}
			if name != "" {
				break
			}
		}
	}
	if name == "" {
		name = area.Ward
	}
	var parts []string
	for _, x := range []string{area.Ward, area.County} {
		if x != "" && x != name {
			parts = append(parts, x)
		}
	}
	out := placeOut{Name: name, Detail: strings.Join(parts, ", "), Latitude: lat, Longitude: lng,
		County: area.County, Subcounty: area.Subcounty, Ward: area.Ward}
	pins.set(key, out, 24*time.Hour)
	return 200, out, nil
}

// rawGeoJSON is a prebuilt body, sent as is (cached by the browser for a day).
type rawGeoJSON []byte
