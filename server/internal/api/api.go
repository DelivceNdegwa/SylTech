// Package api is Syltech's HTTP API (/api/v1), the same JSON contract the dashboard and customer pages use
// (apps/*/api.py in Django). It moves here a group of endpoints at a time; Caddy sends each moved group to syld.
//
// Every response is JSON. Errors have one shape: {"error": {"code", "message", "details"}}. Every value reaching
// SQL is a $n parameter.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/keyring"
	"syltech/internal/payments"
	"syltech/internal/routers"
	"syltech/internal/watch"
)

// Config is what the API needs from syld's settings.
type Config struct {
	SigningKey      string        // JWT_SIGNING_KEY (else DJANGO_SECRET_KEY): signs session tokens
	SecretKey       string        // DJANGO_SECRET_KEY: signs invitation and reset links
	Secure          bool          // cookies only over HTTPS (off in development)
	TrustedOrigins  []string      // DJANGO_CSRF_TRUSTED_ORIGINS
	SiteURL         string        // links in emails
	AccessTTL       time.Duration // ISP dashboard
	RefreshTTL      time.Duration
	PlatformAccess  time.Duration // Syltech's console: shorter
	PlatformRefresh time.Duration
	Debug           bool            // DJANGO_DEBUG: a development machine (sandbox payment accounts count as live)
	AllowDirect     bool            // ROUTER_ALLOW_DIRECT_CONNECTIONS: routers reached without the tunnel (development)
	Scripts         routers.Scripts // what the router setup scripts need
	SetupBase       string          // SETUP_BASE_URL, else PUBLIC_BASE_URL: where routers download their setup
	PublicBase      string          // PUBLIC_BASE_URL: where payment providers send callbacks
	Hold            bool            // SYLD_OUTBOX=hold (the test server, a copy of real data): no SMS or email leaves
}

// Server holds what handlers share.
type Server struct {
	DB      *pgxpool.Pool
	Ring    *keyring.Ring
	Cfg     Config
	Pay     *payments.Payments // nil: built on first use (tests)
	Web     http.Handler       // the dashboard (internal/web); nil: API only
	Live    LiveStates         // nil: nobody shows as online (tests)
	Routers *routers.Routers   // router jobs (verify, Wi-Fi); nil in tests
	Watch   *watch.Watch       // samples, crashes and endpoint timings (the Health page); nil in tests

	limits *limiter
	hashes chan struct{} // one password hash at a time: each takes ~100 MB and already uses every CPU (8 lanes)
	mux    *http.ServeMux
}

func New(db *pgxpool.Pool, ring *keyring.Ring, cfg Config, pay *payments.Payments) *Server {
	s := &Server{DB: db, Ring: ring, Cfg: cfg, Pay: pay, limits: newLimiter(), hashes: make(chan struct{}, 1), mux: http.NewServeMux()}
	s.routes()
	return s
}

// Error is an API error: status, code and message, with optional details.
type Error struct {
	Status  int
	Code    string
	Message string
	Details map[string]any
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func Fail(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

func (e *Error) With(details map[string]any) *Error { e.Details = details; return e }

var (
	errSignIn = func() *Error { return Fail(401, "not_authenticated", "Please sign in.") }
)

// handler is an endpoint: it returns the status and body, or an error.
type handler func(r *Request) (int, any, error)

// Request is one call: the HTTP request, the response (for cookies) and who is calling.
type Request struct {
	*http.Request
	W    http.ResponseWriter
	User *User
	Ten  *Tenant
	srv  *Server
	ip   string
}

// handle registers an endpoint under /api/v1. Auth decides who may call it.
func (s *Server) handle(pattern string, auth authKind, h handler) {
	method, path, _ := strings.Cut(pattern, " ")
	route := method + " /api/v1" + path
	s.mux.HandleFunc(route, func(w http.ResponseWriter, hr *http.Request) {
		r := &Request{Request: hr, W: w, srv: s, ip: clientIP(hr)}
		start := time.Now()
		status, body, err := s.run(r, auth, h, route)
		if s.Watch != nil {
			defer func() {
				failure := ""
				if err != nil && status >= 500 {
					failure = err.Error()
				}
				s.Watch.Request(route, status, time.Since(start), failure)
			}()
		}
		if err != nil {
			var e *Error
			if !errors.As(err, &e) {
				if !errors.Is(err, context.Canceled) {
					slog.Error("api", "path", hr.URL.Path, "err", err)
				}
				e = Fail(500, "server_error", "Something went wrong on our side. Please try again.")
			}
			status = e.Status
			if e.Details == nil {
				e.Details = map[string]any{}
			}
			writeJSON(w, e.Status, map[string]any{"error": map[string]any{"code": e.Code, "message": e.Message, "details": e.Details}})
			return
		}
		writeJSON(w, status, body)
	})
}

func (s *Server) run(r *Request, auth authKind, h handler, route string) (status int, body any, err error) {
	defer func() {
		if p := recover(); p != nil {
			stack := debug.Stack()
			slog.Error("api panic", "path", r.URL.Path, "panic", p, "stack", string(stack))
			if s.Watch != nil {
				s.Watch.Crash("request", route, p, stack)
			}
			err = errors.New("panic")
		}
	}()
	if err := s.authenticate(r, auth); err != nil {
		return 0, nil, err
	}
	return h(r)
}

// ServeHTTP: the dashboard for anything outside /api/, else security headers and the routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.Web != nil && !strings.HasPrefix(r.URL.Path, "/api/") {
		s.Web.ServeHTTP(w, r)
		return
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "same-origin")
	s.mux.ServeHTTP(w, r)
}

// HTTPServer is the public listener, with limits that stop slow or oversized clients from holding connections.
func (s *Server) HTTPServer(addr string) *http.Server {
	return &http.Server{Addr: addr, Handler: s, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 32 << 10}
}

// download is a file sent as an attachment (never cached: vouchers and exports are as good as cash).
type download struct {
	Name, Type string
	Data       []byte
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	if d, ok := body.(streamed); ok {
		writeStreamed(w, status, d)
		return
	}
	if d, ok := body.(download); ok {
		w.Header().Set("Content-Type", d.Type)
		w.Header().Set("Content-Disposition", `attachment; filename="`+d.Name+`"`)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(d.Data)
		return
	}
	if p, ok := body.(picture); ok { // a QR code: the browser may keep it a few minutes, for this person only
		w.Header().Set("Content-Type", p.Type)
		w.Header().Set("Cache-Control", "private, max-age=300")
		if p.Download != "" {
			w.Header().Set("Content-Disposition", `attachment; filename="`+p.Download+`"`)
		}
		w.WriteHeader(status)
		_, _ = w.Write(p.Data)
		return
	}
	if p, ok := body.(plainText); ok {
		writePlain(w, p)
		return
	}
	if b, ok := body.(publicJSON); ok { // the same for everyone: browsers may keep it a minute
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=60")
		w.WriteHeader(status)
		_, _ = w.Write(b)
		return
	}
	if b, ok := body.(rawJSON); ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(b)
		return
	}
	if g, ok := body.(rawGeoJSON); ok {
		w.Header().Set("Content-Type", "application/geo+json")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		w.WriteHeader(status)
		_, _ = w.Write(g)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}

// decode reads a JSON body (at most 64 KB) into v. Unknown fields are ignored, as before.
func (r *Request) decode(v any) error { return r.decodeUpTo(v, 64<<10) }

// decodeUpTo is decode with another size limit (a guide's text is far longer than any form).
func (r *Request) decodeUpTo(v any, limit int64) error {
	body := http.MaxBytesReader(r.W, r.Body, limit)
	if err := json.NewDecoder(body).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return Fail(413, "too_large", "That's too much data.")
		}
		return invalid("non_field", "Send valid JSON.")
	}
	return nil
}

// invalid is a 422 for one field, the shape the dashboard's forms read.
func invalid(field, message string) *Error {
	return Fail(422, "validation_error", message).With(map[string]any{"fields": map[string]string{field: message}})
}

// clientIP: the caller's address. Behind Caddy (on the Docker network) the last X-Forwarded-For entry is the one
// Caddy added; a client can't forge it. Anywhere else the header is ignored.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip != nil && (ip.IsPrivate() || ip.IsLoopback()) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if last := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(last) != nil {
				return last
			}
		}
	}
	return host
}

// Time is a timestamp as the API has always written it: UTC, microseconds when there are any, "Z".
type Time time.Time

func (t Time) MarshalJSON() ([]byte, error) {
	u := time.Time(t).UTC()
	layout := "2006-01-02T15:04:05Z"
	if u.Nanosecond()/1000 != 0 {
		layout = "2006-01-02T15:04:05.000000Z"
	}
	return []byte(`"` + u.Format(layout) + `"`), nil
}
