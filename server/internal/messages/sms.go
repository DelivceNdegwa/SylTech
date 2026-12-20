package messages

// SMS through each ISP's own provider (apps/sms). A provider is a template platform admins keep as data: strings
// with {{placeholders}}. Safety: templates are never executed; each placeholder is replaced by a plain value and
// only then is the request encoded (JSON, form or query), so a value can't break out of its field. URLs are fixed,
// https, and the connection is only ever made to a public address (checked on the address actually dialled, so a
// DNS answer can't point it inside). Redirects aren't followed; time and response size are capped.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

var token = regexp.MustCompile(`\{\{\s*([a-z_][a-z0-9_.]*)\s*\}\}`)

const maxResponse = 64 << 10

var gsm7 = map[rune]bool{}
var gsm7Ext = map[rune]bool{}

func init() {
	for _, r := range "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà" {
		gsm7[r] = true
	}
	for _, r := range "^{}\\[~]|€" {
		gsm7Ext[r] = true
	}
}

// Units is how many SMS parts a text costs: 160 GSM-7 characters (153 per part when split), or 70/67 otherwise.
func Units(text string) int {
	n, plain := 0, true
	for _, r := range text {
		switch {
		case gsm7Ext[r]:
			n += 2
		case gsm7[r]:
			n++
		default:
			plain = false
		}
	}
	if plain {
		if n <= 160 {
			return 1
		}
		return int(math.Ceil(float64(n) / 153))
	}
	u := len(utf16.Encode([]rune(text)))
	if u <= 70 {
		return 1
	}
	return int(math.Ceil(float64(u) / 67))
}

// PhoneFor: numbers are stored as 2547XXXXXXXX; providers want different shapes.
func PhoneFor(format, phone string) string {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, phone)
	if strings.HasPrefix(digits, "0") {
		digits = "254" + digits[1:]
	}
	switch format {
	case "+254":
		return "+" + digits
	case "0":
		if len(digits) >= 3 {
			return "0" + digits[3:]
		}
	}
	return digits
}

// Provider is an SMS company's template.
type Provider struct {
	Name, Method, URL, BodyFormat, PhoneFormat, SuccessPath, MessageIDPath, ErrorPath string
	Headers                                                                           map[string]string
	Params                                                                            map[string]any
	SuccessValues                                                                     []any
}

func fill(v any, values map[string]string) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = fill(e, values)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = fill(e, values)
		}
		return out
	case string:
		if m := token.FindStringSubmatch(strings.TrimSpace(x)); m != nil && m[0] == strings.TrimSpace(x) {
			return values[m[1]] // a field that is just one placeholder keeps the value as-is
		}
		return token.ReplaceAllStringFunc(x, func(s string) string { return values[token.FindStringSubmatch(s)[1]] })
	}
	return v
}

// pyStr renders a filled value the way Python's str() did for form and query fields.
func pyStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case float64:
		if x == math.Trunc(x) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case nil:
		return "None"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// sendError: retryable ones (the provider couldn't be reached) are tried again later.
type sendError struct {
	msg       string
	retryable bool
}

func (e *sendError) Error() string { return e.msg }

// Build turns the template into one HTTP request.
func (p Provider) Build(secrets map[string]string, sender, to, message string) (*http.Request, error) {
	values := map[string]string{"to": PhoneFor(p.PhoneFormat, to), "message": message, "sender": sender}
	for k, v := range secrets {
		values["secret."+k] = v
	}
	headers := http.Header{}
	for k, v := range p.Headers {
		hv := fmt.Sprint(fill(v, values))
		if strings.ContainsAny(hv, "\r\n") {
			return nil, &sendError{msg: "A header value contains a line break."}
		}
		headers.Set(k, hv)
	}
	fields, _ := fill(p.Params, values).(map[string]any)
	u, err := url.Parse(p.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return nil, &sendError{msg: "The provider's address must start with https://"}
	}
	var body io.Reader
	form := url.Values{}
	for k, v := range fields {
		form.Set(k, pyStr(v))
	}
	switch p.BodyFormat {
	case "json":
		b, _ := json.Marshal(fields)
		body = bytes.NewReader(b)
		if headers.Get("Content-Type") == "" {
			headers.Set("Content-Type", "application/json")
		}
	case "form":
		body = strings.NewReader(form.Encode())
		if headers.Get("Content-Type") == "" {
			headers.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	default:
		q := u.Query()
		for k, v := range form {
			q[k] = v
		}
		u.RawQuery = q.Encode()
	}
	if headers.Get("Accept") == "" {
		headers.Set("Accept", "application/json")
	}
	req, err := http.NewRequest(p.Method, u.String(), body)
	if err != nil {
		return nil, &sendError{msg: err.Error()}
	}
	req.Header = headers
	return req, nil
}

// public: not private, loopback, link-local, multicast, carrier-grade NAT, or otherwise reserved.
func public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsMulticast() {
		return false
	}
	for _, p := range []string{"100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24",
		"203.0.113.0/24", "240.0.0.0/4", "2001:db8::/32", "64:ff9b::/96"} {
		if netip.MustParsePrefix(p).Contains(a) {
			return false
		}
	}
	return true
}

var errNotPublic = errors.New("that address isn't on the public internet")

// Client is the HTTP client for providers: public addresses only (checked on the dialled address), no redirects.
var Client = &http.Client{
	Timeout: 10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
	Transport: &http.Transport{
		DialContext: (&net.Dialer{Timeout: 5 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !public(ap.Addr()) {
				return errNotPublic
			}
			return nil
		}}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		MaxIdleConnsPerHost: 4,
	},
}

// Dig reads the value at a dotted path like responses.0.respose-code (numbers index lists).
func Dig(data any, path string) any {
	cur := data
	for _, part := range strings.Split(path, ".") {
		if part == "" {
			continue
		}
		switch x := cur.(type) {
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			cur = x[i]
		case map[string]any:
			v, ok := x[part]
			if !ok {
				return nil
			}
			cur = v
		default:
			return nil
		}
	}
	return cur
}

// Result is what the provider said.
type Result struct {
	OK               bool
	Status           int
	MessageID, Error string
}

// Send sends the request and reads the answer by the template's rules.
func (p Provider) Send(ctx context.Context, req *http.Request) (Result, error) {
	r, _, err := p.sendRaw(ctx, req)
	return r, err
}

// sendRaw is Send that also returns the provider's answer as text (shown on the test screen).
func (p Provider) sendRaw(ctx context.Context, req *http.Request) (Result, string, error) {
	if h := strings.ToLower(req.URL.Hostname()); h == "localhost" || strings.HasSuffix(h, ".local") ||
		strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".localhost") {
		return Result{}, "", &sendError{msg: "That address isn't on the public internet."}
	}
	res, err := Client.Do(req.WithContext(ctx))
	if err != nil {
		if errors.Is(err, errNotPublic) {
			return Result{}, "", &sendError{msg: "That address isn't on the public internet."}
		}
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return Result{}, "", &sendError{msg: "The provider didn't answer in time.", retryable: true}
		}
		return Result{}, "", &sendError{msg: "Couldn't reach the provider.", retryable: true}
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, maxResponse))
	var data any
	parsed := json.Unmarshal(raw, &data) == nil
	ok := res.StatusCode >= 200 && res.StatusCode < 300
	if p.SuccessPath != "" {
		got := any(nil)
		if parsed {
			got = Dig(data, p.SuccessPath)
		}
		match := false
		for _, v := range p.SuccessValues {
			if got != nil && pyStr(got) == pyStr(v) {
				match = true
			}
		}
		ok = ok && match
	}
	r := Result{OK: ok, Status: res.StatusCode}
	if p.MessageIDPath != "" && parsed {
		if v := Dig(data, p.MessageIDPath); v != nil && pyStr(v) != "" {
			r.MessageID = cut(pyStr(v), 80)
		}
	}
	if !ok {
		var detail any
		if p.ErrorPath != "" && parsed {
			detail = Dig(data, p.ErrorPath)
		}
		if detail != nil && pyStr(detail) != "" {
			r.Error = cut(pyStr(detail), 255)
		} else {
			r.Error = cut(fmt.Sprintf("The provider answered %d: %s", res.StatusCode, cut(string(raw), 140)), 255)
		}
	}
	return r, strings.ToValidUTF8(string(raw), "�"), nil
}
