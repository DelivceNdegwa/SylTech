// Package web serves the dashboard: the Next.js static export, built into the binary (dist/, filled by the
// Dockerfile). It does what the frontend's own Caddy did:
//   - a cheap sign-in hint (signed-out visitors go to the sign-in page; the API is the real authority),
//   - one shell page per dynamic route (/packages/<id> serves packages/_.html; the page reads the id),
//   - /dev (the development test bench) is never served, and the retired /account/<slug> address redirects,
//   - hashed build files are cached for a year, pages revalidate (an ETag) so a deploy shows at once,
//   - text files were gzipped at build time and are sent as they are (no compressing per request).
package web

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

//go:embed all:dist
var dist embed.FS

// file: where a build file and its gzipped copy are, and its version tag. The bytes stay in the binary (read from
// there per request, never copied into memory), so the dashboard costs syld almost no RAM.
type file struct {
	name, gz string
	etag     string
}

// Site is the dashboard. New indexes every file once, so finding one is a map lookup.
type Site struct {
	root  fs.FS
	files map[string]*file
}

// New loads the embedded build; ok is false when the binary was built without one (tests, local `go build`).
func New() (s *Site, ok bool) {
	root, _ := fs.Sub(dist, "dist")
	return load(root)
}

func load(root fs.FS) (s *Site, ok bool) {
	s = &Site{root: root, files: map[string]*file{}}
	_ = fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == "README" {
			return err
		}
		name := "/" + p
		if plain, isGz := strings.CutSuffix(name, ".gz"); isGz {
			if f := s.files[plain]; f != nil {
				f.gz = p
			} else {
				s.files[plain] = &file{gz: p}
			}
			return nil
		}
		f := s.files[name]
		if f == nil {
			f = &file{}
			s.files[name] = f
		}
		in, err := root.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		h := sha256.New() // streamed: the file isn't held in memory to be hashed
		if _, err := io.Copy(h, in); err != nil {
			return err
		}
		f.name, f.etag = p, `"`+base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:12])+`"`
		return nil
	})
	for name, f := range s.files {
		if f.name == "" { // a .gz without its file: not ours to serve
			delete(s.files, name)
		}
	}
	return s, s.files["/index.html"] != nil
}

var (
	oldAccount = regexp.MustCompile(`^/account/([^/]+)/?$`)
	shell      = regexp.MustCompile(`^/(routers|subscribers|packages|settings/billing|platform/billing|platform/content/guides|guides|portal)/[^/]+?(\.txt)?$`)
	ispSetup   = regexp.MustCompile(`^/platform/isps/[^/]+/setup(\.txt)?$`)
	hasExt     = regexp.MustCompile(`\.[A-Za-z0-9]+$`)
	ispPublic  = []string{"/login", "/signup", "/join", "/forgot", "/reset", "/portal/", "/account", "/guides", "/find", "/privacy", "/terms"}
	platPublic = []string{"/platform/login", "/platform/join", "/platform/forgot", "/platform/reset"}
)

func (s *Site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := r.URL.Path
	if m := oldAccount.FindStringSubmatch(p); m != nil {
		redirect(w, "/account?from="+url.QueryEscape(m[1]))
		return
	}
	if p == "/dev" || strings.HasPrefix(p, "/dev/") || p == "/dev.html" || p == "/dev.txt" {
		s.notFound(w, r)
		return
	}
	// A person opening a page's route data (/subscribers/<id>.txt) by itself: Next.js does this when its own
	// background fetch fails (the Wi-Fi dropped mid-click) and it falls back to a full load of that address.
	// Send them to the page; the dashboard's own fetches carry an RSC header and are left alone.
	to, data := s.pageOf(p)
	if data && r.Header.Get("RSC") == "" &&
		(r.Header.Get("Sec-Fetch-Mode") == "navigate" || r.Header.Get("Sec-Fetch-Dest") == "document") {
		if r.URL.RawQuery != "" {
			to += "?" + r.URL.RawQuery
		}
		redirect(w, to)
		return
	}
	// a page's route data follows its page's sign-in rule (it holds no data, but nothing of a private page is public)
	page, gate := !hasExt.MatchString(p), p
	if data {
		page, gate = true, to
	}
	if gate == "/platform" || strings.HasPrefix(gate, "/platform/") {
		if page && !prefixed(gate, platPublic) && !signedIn(r, "syl_padmin_access", "syl_padmin_session") {
			redirect(w, "/platform/login?next="+url.QueryEscape(gate))
			return
		}
		if p == "/platform" {
			redirect(w, "/platform/overview")
			return
		}
	} else if page && gate != "/" && !prefixed(gate, ispPublic) && !strings.HasPrefix(gate, "/_next/") &&
		!signedIn(r, "syl_access", "syl_session") {
		redirect(w, "/login?next="+url.QueryEscape(gate))
		return
	}

	if s.files[p] == nil && s.files[p+".html"] == nil {
		if m := shell.FindStringSubmatch(p); m != nil {
			p = "/" + m[1] + "/_" + m[2]
		}
	}
	if m := ispSetup.FindStringSubmatch(p); m != nil {
		p = "/platform/isps/_/setup" + m[1]
	}
	for _, try := range []string{p, p + ".html", strings.TrimSuffix(p, "/") + "/index.html"} {
		if f := s.files[try]; f != nil {
			if strings.HasPrefix(try, "/_next/static/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			s.send(w, r, try, f, http.StatusOK)
			return
		}
	}
	s.notFound(w, r)
}

func (s *Site) notFound(w http.ResponseWriter, r *http.Request) {
	if f := s.files["/404.html"]; f != nil {
		w.Header().Set("Cache-Control", "no-cache")
		s.send(w, r, "/404.html", f, http.StatusNotFound)
		return
	}
	http.NotFound(w, r)
}

func (s *Site) send(w http.ResponseWriter, r *http.Request, name string, f *file, status int) {
	h := w.Header()
	h.Set("Content-Type", contentType(name))
	h.Set("X-Content-Type-Options", "nosniff")
	which, etag := f.name, f.etag
	if f.gz != "" {
		h.Add("Vary", "Accept-Encoding")
		if acceptsGzip(r) {
			h.Set("Content-Encoding", "gzip")
			which, etag = f.gz, strings.TrimSuffix(f.etag, `"`)+`-gz"` // each encoding its own version tag
		}
	}
	in, err := s.root.Open(which)
	if err != nil {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	defer in.Close()
	if status == http.StatusOK {
		if rs, ok := in.(io.ReadSeeker); ok {
			// If-None-Match (304), Range and HEAD the standard way; a zero time: the ETag is the version
			h.Set("ETag", etag)
			http.ServeContent(w, r, "", time.Time{}, rs)
			return
		}
	}
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, in)
	}
}

// pageOf: for a page's route-data address (/x.txt, /x/index.txt, /subscribers/<id>.txt), the page's own address.
func (s *Site) pageOf(p string) (string, bool) {
	t, ok := strings.CutSuffix(p, ".txt")
	if !ok || t == "" {
		return "", false
	}
	if t == "/index" {
		return "/", true
	}
	t = strings.TrimSuffix(t, "/index")
	if s.files[t+".html"] != nil || s.files[t+"/index.html"] != nil || shell.MatchString(t) || ispSetup.MatchString(t) {
		return t, true
	}
	return "", false
}

func redirect(w http.ResponseWriter, to string) {
	w.Header().Set("Location", to)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusFound)
}

func prefixed(p string, prefixes []string) bool {
	for _, x := range prefixes {
		if strings.HasPrefix(p, x) {
			return true
		}
	}
	return false
}

// signedIn: one of the session cookies is present (only a hint: every API call checks the session itself).
func signedIn(r *http.Request, names ...string) bool {
	for _, n := range names {
		if c, err := r.Cookie(n); err == nil && c.Value != "" {
			return true
		}
	}
	return false
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		enc, q, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.TrimSpace(enc) == "gzip" && strings.ReplaceAll(q, " ", "") != "q=0" {
			return true
		}
	}
	return false
}

var types = map[string]string{
	".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8",
	".json": "application/json", ".txt": "text/plain; charset=utf-8", ".svg": "image/svg+xml", ".png": "image/png",
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".ico": "image/x-icon", ".woff2": "font/woff2",
	".woff": "font/woff", ".xml": "application/xml", ".webmanifest": "application/manifest+json", ".map": "application/json",
}

func contentType(name string) string {
	if t, ok := types[path.Ext(name)]; ok {
		return t
	}
	return "application/octet-stream"
}
