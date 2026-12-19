// Package geo: which county, sub-county and ward a point is in, offline (apps/geo/kenya.py). The map
// (geoBoundaries; ~1.6 MB, ~0.5 MB compressed in the binary) is read on first use; a lookup checks bounding boxes
// first, so it takes well under a millisecond.
package geo

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"sort"
	"strings"
	"sync"
)

//go:embed kenya.json.gz
var raw []byte

type poly [][][2]float64 // outer ring, then holes

type place struct {
	Name   string     `json:"name"`
	BBox   [4]float64 `json:"bbox"`
	Polys  []poly     `json:"polys"`
	County int        `json:"county"`
	Sub    int        `json:"sub"`
}

type data struct {
	Source      string  `json:"source"`
	Counties    []place `json:"counties"`
	Subcounties []place `json:"subcounties"`
	Wards       []place `json:"wards"`
}

var load = sync.OnceValue(func() *data {
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		panic(err)
	}
	d := &data{}
	if err := json.NewDecoder(zr).Decode(d); err != nil {
		panic(err)
	}
	return d
})

func insideRing(x, y float64, ring [][2]float64) bool {
	hit := false
	j := len(ring) - 1
	for i := range ring {
		xi, yi, xj, yj := ring[i][0], ring[i][1], ring[j][0], ring[j][1]
		if (yi > y) != (yj > y) && x < (xj-xi)*(y-yi)/(yj-yi)+xi {
			hit = !hit
		}
		j = i
	}
	return hit
}

func contains(polys []poly, x, y float64) bool {
	for _, p := range polys {
		if len(p) == 0 || !insideRing(x, y, p[0]) {
			continue
		}
		hole := false
		for _, h := range p[1:] {
			if insideRing(x, y, h) {
				hole = true
				break
			}
		}
		if !hole {
			return true
		}
	}
	return false
}

func inBox(b [4]float64, x, y float64) bool { return b[0] <= x && x <= b[2] && b[1] <= y && y <= b[3] }

// Area is where a point is. Subcounty and Ward are empty when the ward map disagrees with the county map.
type Area struct{ County, Subcounty, Ward string }

// Locate: the area at a point, or false outside Kenya. The county comes from the county map (authoritative); the
// ward map adds ward and sub-county only when it agrees on the county (the surveys' borders differ slightly).
func Locate(lat, lng float64) (Area, bool) {
	d := load()
	x, y := lng, lat
	county := -1
	for i, c := range d.Counties {
		if inBox(c.BBox, x, y) && contains(c.Polys, x, y) {
			county = i
			break
		}
	}
	var ward *place
	for i := range d.Wards {
		if w := &d.Wards[i]; inBox(w.BBox, x, y) && contains(w.Polys, x, y) {
			ward = w
			break
		}
	}
	if county < 0 {
		if ward == nil {
			return Area{}, false
		}
		county = ward.County
	}
	if ward == nil || ward.County != county {
		return Area{County: d.Counties[county].Name}, true
	}
	return Area{County: d.Counties[county].Name, Subcounty: d.Subcounties[ward.Sub].Name, Ward: ward.Name}, true
}

// Counties: the county names, sorted.
func Counties() []string {
	d := load()
	out := make([]string, len(d.Counties))
	for i, c := range d.Counties {
		out[i] = c.Name
	}
	sort.Strings(out)
	return out
}

type feature struct {
	Type       string            `json:"type"`
	Properties map[string]string `json:"properties"`
	Geometry   geometry          `json:"geometry"`
}

type geometry struct {
	Type        string `json:"type"`
	Coordinates []poly `json:"coordinates"`
}

type collection struct {
	Type        string    `json:"type"`
	Attribution string    `json:"attribution"`
	Features    []feature `json:"features"`
}

var rendered sync.Map // key -> []byte, built once

func cached(key string, build func() any) []byte {
	if b, ok := rendered.Load(key); ok {
		return b.([]byte)
	}
	b, _ := json.Marshal(build())
	rendered.Store(key, b)
	return b
}

// CountiesGeoJSON: county outlines for the maps.
func CountiesGeoJSON() []byte {
	return cached("counties", func() any {
		d := load()
		c := collection{Type: "FeatureCollection", Attribution: d.Source, Features: []feature{}}
		for _, k := range d.Counties {
			c.Features = append(c.Features, feature{"Feature", map[string]string{"name": k.Name}, geometry{"MultiPolygon", k.Polys}})
		}
		return c
	})
}

// WardsGeoJSON: one county's ward outlines; nil if there's no such county.
func WardsGeoJSON(county string) []byte {
	d := load()
	idx := -1
	for i, c := range d.Counties {
		if strings.EqualFold(c.Name, county) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil
	}
	return cached("wards:"+strings.ToLower(county), func() any {
		c := collection{Type: "FeatureCollection", Attribution: d.Source, Features: []feature{}}
		for _, w := range d.Wards {
			if w.County == idx {
				c.Features = append(c.Features, feature{"Feature", map[string]string{"name": w.Name, "subcounty": d.Subcounties[w.Sub].Name},
					geometry{"MultiPolygon", w.Polys}})
			}
		}
		return c
	})
}
