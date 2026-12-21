package web

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func gz(s string) []byte {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return b.Bytes()
}

func site(t *testing.T) *Site {
	s, ok := load(fstest.MapFS{
		"index.html":                 {Data: []byte("home")},
		"index.html.gz":              {Data: gz("home")},
		"404.html":                   {Data: []byte("missing")},
		"login.html":                 {Data: []byte("login")},
		"routers.html":               {Data: []byte("routers")},
		"routers/_.html":             {Data: []byte("router shell")},
		"routers/_.txt":              {Data: []byte("router rsc")},
		"platform/login.html":        {Data: []byte("platform login")},
		"platform/overview.html":     {Data: []byte("overview")},
		"platform/isps/_/setup.html": {Data: []byte("isp setup")},
		"_next/static/a1/app.js":     {Data: []byte("js")},
		"favicon.ico":                {Data: []byte("ico")},
		"dev.html":                   {Data: []byte("bench")},
		"README":                     {Data: []byte("not served")},
	})
	if !ok {
		t.Fatal("index.html loads")
	}
	return s
}

func get(s *Site, path string, cookie string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	if cookie != "" {
		r.AddCookie(&http.Cookie{Name: cookie, Value: "x"})
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestRules(t *testing.T) {
	s := site(t)
	for _, c := range []struct {
		path, cookie string
		status       int
		body, loc    string
	}{
		{"/", "", 200, "home", ""},
		{"/login", "", 200, "login", ""},
		{"/routers", "", 302, "", "/login?next=%2Frouters"},
		{"/routers", "syl_session", 200, "routers", ""},
		{"/routers/7f3c", "syl_access", 200, "router shell", ""},
		{"/routers/7f3c.txt", "syl_access", 200, "router rsc", ""},
		{"/platform", "", 302, "", "/platform/login?next=%2Fplatform"},
		{"/platform", "syl_padmin_session", 302, "", "/platform/overview"},
		{"/platform/overview", "syl_session", 302, "", "/platform/login?next=%2Fplatform%2Foverview"},
		{"/platform/overview", "syl_padmin_access", 200, "overview", ""},
		{"/platform/login", "", 200, "platform login", ""},
		{"/platform/isps/abc/setup", "syl_padmin_access", 200, "isp setup", ""},
		{"/account/westside", "", 302, "", "/account?from=westside"},
		{"/dev", "syl_session", 404, "missing", ""},
		{"/dev.html", "syl_session", 404, "missing", ""},
		{"/README", "syl_session", 404, "missing", ""},
		{"/favicon.ico", "", 200, "ico", ""},
		{"/nowhere", "syl_session", 404, "missing", ""},
	} {
		w := get(s, c.path, c.cookie)
		if w.Code != c.status || (c.body != "" && w.Body.String() != c.body) || w.Header().Get("Location") != c.loc {
			t.Errorf("%s (%s): %d %q -> %q", c.path, c.cookie, w.Code, w.Body.String(), w.Header().Get("Location"))
		}
	}
}

// A page's route data opened as a page (the dashboard's fetch failed mid-click) goes to the page; the dashboard's own
// fetches (RSC header) still get the data; and signed out, the data is as closed as its page.
func TestRouteData(t *testing.T) {
	s := site(t)
	nav := []string{"Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"}
	for _, c := range []struct {
		path, cookie string
		hdr          []string
		status       int
		body, loc    string
	}{
		{"/routers/7f3c.txt", "syl_access", nav, 302, "", "/routers/7f3c"},
		{"/routers/7f3c.txt?tab=map", "syl_access", nav, 302, "", "/routers/7f3c?tab=map"},
		{"/routers.txt", "syl_access", nav, 302, "", "/routers"},
		{"/index.txt", "", nav, 302, "", "/"},
		{"/routers/7f3c.txt", "syl_access", []string{"RSC", "1"}, 200, "router rsc", ""},
		{"/routers/7f3c.txt", "", []string{"RSC", "1"}, 302, "", "/login?next=%2Frouters%2F7f3c"},
		{"/platform/isps/abc/setup.txt", "", nil, 302, "", "/platform/login?next=%2Fplatform%2Fisps%2Fabc%2Fsetup"},
	} {
		w := get(s, c.path, c.cookie, c.hdr...)
		if w.Code != c.status || (c.body != "" && w.Body.String() != c.body) || w.Header().Get("Location") != c.loc {
			t.Errorf("%s (%s): %d %q -> %q", c.path, c.cookie, w.Code, w.Body.String(), w.Header().Get("Location"))
		}
	}
}

func TestCachingAndGzip(t *testing.T) {
	s := site(t)
	if w := get(s, "/_next/static/a1/app.js", ""); w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" ||
		w.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Fatal("build files are kept a year:", w.Header())
	}
	plain := get(s, "/", "")
	if plain.Header().Get("Cache-Control") != "no-cache" || plain.Header().Get("Content-Encoding") != "" || plain.Body.String() != "home" {
		t.Fatal("pages revalidate:", plain.Header())
	}
	zipped := get(s, "/", "", "Accept-Encoding", "br, gzip")
	if zipped.Header().Get("Content-Encoding") != "gzip" || !bytes.Equal(zipped.Body.Bytes(), gz("home")) ||
		zipped.Header().Get("ETag") == plain.Header().Get("ETag") {
		t.Fatal("gzipped at build time:", zipped.Header())
	}
	if w := get(s, "/", "", "If-None-Match", plain.Header().Get("ETag")); w.Code != http.StatusNotModified {
		t.Fatal("unchanged page: 304, got", w.Code)
	}
	r := httptest.NewRequest("POST", "/", nil)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatal("only GET and HEAD")
	}
}
