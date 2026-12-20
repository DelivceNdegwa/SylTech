package messages

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// What Settings → SMS and Platform → SMS need beyond sending: the wording rules, a provider template's checks,
// reading a provider's example curl command, and who a broadcast would reach.

// Action is an automatic message: its name, when it goes, and the default wording.
type Action struct{ Key, Name, When, Body string }

// ActionList in the order the screen shows them (apps/sms/services.py ACTIONS).
var ActionList = []Action{
	{"payment_received", "Payment received", "A customer pays by M-Pesa and their package starts.", Actions["payment_received"]},
	{"expiry_reminder", "Expiry reminder", "About a day before a home (PPPoE) customer's package ends.", Actions["expiry_reminder"]},
	{"expired", "Package ended", "A home (PPPoE) customer's package has just ended.", Actions["expired"]},
}

// ActionByKey finds an automatic message.
func ActionByKey(k string) (Action, bool) {
	for _, a := range ActionList {
		if a.Key == k {
			return a, true
		}
	}
	return Action{}, false
}

// Placeholders a message may use, in the order the screen lists them.
var Placeholders = [][2]string{
	{"name", "Customer's name (or 'there')"}, {"package", "Package name"}, {"amount", "Amount paid, e.g. 60"},
	{"expires", "When their time ends, e.g. Tue 16 Nov, 9:00 PM"}, {"receipt", "M-Pesa receipt"},
	{"login", "Their login: the Wi-Fi login code (hotspot) or PPPoE username"}, {"isp", "Your business name"},
	{"isp_phone", "Your contact phone"},
}

// PlaceholdersJSON keeps that order (a Go map would sort it).
func PlaceholdersJSON() json.RawMessage {
	var b strings.Builder
	b.WriteByte('{')
	for i, p := range Placeholders {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(p[0])
		v, _ := json.Marshal(p[1])
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return json.RawMessage(b.String())
}

// CheckText: a message to save or send. Returns the trimmed text, or what's wrong with it.
func CheckText(body string) (string, string) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", "Write the message."
	}
	if len([]rune(body)) > maxBody {
		return "", "Keep it under 640 characters."
	}
	var unknown []string
	for _, m := range placeholder.FindAllStringSubmatch(body, -1) {
		known := false
		for _, p := range Placeholders {
			known = known || p[0] == m[1]
		}
		if !known {
			unknown = append(unknown, m[1])
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		names := make([]string, len(Placeholders))
		for i, p := range Placeholders {
			names[i] = "{{" + p[0] + "}}"
		}
		return "", "Unknown placeholder {{" + unknown[0] + "}}. Available: " + strings.Join(names, ", ")
	}
	return body, ""
}

// SendNow sends one queued message at once (a test from Settings → SMS): sent, failed, retry or skipped.
func (t *Texter) SendNow(ctx context.Context, id int64) (string, error) { return t.deliver(ctx, id) }

// ---- who a broadcast reaches ------------------------------------------------------------------------------------

// Reach counts the different phone numbers a broadcast would go to, and the newest such customer (for a sample).
func Reach(ctx context.Context, db DB, isp string, a AudienceFilter) (int, *Customer, error) {
	var n int
	if err := db.QueryRow(ctx, `SELECT count(DISTINCT s.phone)`+customerFrom+audienceWhere, isp, a.Kind, a.State, a.RouterID, a.PackageID).
		Scan(&n); err != nil {
		return 0, nil, err
	}
	if n == 0 {
		return 0, nil, nil
	}
	c, err := ScanCustomer(db.QueryRow(ctx, audienceQuery+` ORDER BY s.created_at DESC LIMIT 1`, isp, a.Kind, a.State, a.RouterID, a.PackageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return n, nil, nil
	}
	return n, &c, err
}

// Sample: the message as that customer would get it.
func Sample(body string, c *Customer) string { return Render(body, c.context("", "")) }

// ---- a provider template, as Platform → SMS saves it -----------------------------------------------------------

// Template is a provider template being saved.
type Template struct {
	URL, Method, BodyFormat, SuccessPath string
	Headers                              map[string]string
	Params                               map[string]any
	Keys                                 []string // the credentials' keys
	Labels                               []string
	SuccessValues                        []string
}

var (
	headerName = regexp.MustCompile(`^[A-Za-z0-9-]{1,60}$`)
	fieldKey   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
)

func names(v any, out map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for _, e := range x {
			names(e, out)
		}
	case []any:
		for _, e := range x {
			names(e, out)
		}
	case string:
		for _, m := range token.FindAllStringSubmatch(x, -1) {
			out[m[1]] = true
		}
	}
}

// pyRepr quotes a name as Python's repr() does in the messages.
func pyRepr(s string) string {
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		return `"` + s + `"`
	}
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), "'", `\'`) + "'"
}

// Validate says, in plain words, why a template can't be used safely ("" when it can).
func (t Template) Validate() string {
	u, err := url.Parse(t.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return "The address must start with https://"
	}
	if token.MatchString(t.URL) {
		return "Put values like {{to}} in the fields, not in the address."
	}
	host := strings.ToLower(u.Hostname())
	if a, err := netip.ParseAddr(host); err == nil {
		if !public(a) {
			return "That address isn't on the public internet."
		}
	} else if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".localhost") {
		return "That address isn't on the public internet."
	}
	if t.Method != "GET" && t.Method != "POST" {
		return "Use GET or POST."
	}
	if t.Method == "GET" && t.BodyFormat != "query" {
		return "GET requests send their fields in the query string."
	}
	seen := map[string]bool{}
	for i, k := range t.Keys {
		if !fieldKey.MatchString(k) || strings.TrimSpace(t.Labels[i]) == "" {
			return "Each credential needs a key (lowercase letters, digits, _) and a label."
		}
		if seen[k] {
			return "Two credentials have the same key."
		}
		seen[k] = true
	}
	headerNames := make([]string, 0, len(t.Headers))
	for k := range t.Headers {
		headerNames = append(headerNames, k)
	}
	sort.Strings(headerNames)
	for _, k := range headerNames {
		if !headerName.MatchString(k) {
			return "Header " + pyRepr(k) + " isn't valid."
		}
	}
	if len(t.Params) == 0 {
		return "Add the fields the provider expects (at least the number and the message)."
	}
	used := map[string]bool{}
	for _, v := range t.Headers {
		names(v, used)
	}
	names(map[string]any(t.Params), used)
	var unknown []string
	for n := range used {
		if n != "to" && n != "message" && n != "sender" && !(strings.HasPrefix(n, "secret.") && seen[strings.TrimPrefix(n, "secret.")]) {
			unknown = append(unknown, n)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return "Unknown placeholder {{" + unknown[0] + "}}. Use {{to}}, {{message}}, {{sender}} or {{secret.<credential key>}}."
	}
	if !used["to"] || !used["message"] {
		return "The fields must include {{to}} and {{message}}."
	}
	if t.SuccessPath != "" && len(t.SuccessValues) == 0 {
		return "Say which values at that path mean success."
	}
	return ""
}

// Preview is what a request would send, credentials blanked: shown on the test screen.
func Preview(req *http.Request, secrets map[string]string) map[string]any {
	hide := func(s string) string {
		for _, v := range secrets {
			if len([]rune(v)) >= 3 {
				s = strings.ReplaceAll(s, v, "••••••")
			}
		}
		return s
	}
	headers := map[string]string{}
	for k := range req.Header {
		headers[k] = hide(req.Header.Get(k))
	}
	body := ""
	if req.GetBody != nil {
		if r, err := req.GetBody(); err == nil {
			var b strings.Builder
			buf := make([]byte, 4096)
			for {
				n, err := r.Read(buf)
				b.Write(buf[:n])
				if err != nil || b.Len() > 64<<10 {
					break
				}
			}
			body = hide(strings.ToValidUTF8(b.String(), "�"))
		}
	}
	return map[string]any{"method": req.Method, "url": req.URL.String(), "headers": headers, "body": body}
}

// LoadProvider reads a provider template for sending a test.
func LoadProvider(ctx context.Context, db DB, id string) (Provider, error) {
	var p Provider
	var headers, params, success []byte
	err := db.QueryRow(ctx, `SELECT name, method, url, body_format, phone_format, success_path, message_id_path, error_path,
		headers, params, success_values FROM sms_provider WHERE id = $1`, id).Scan(&p.Name, &p.Method, &p.URL, &p.BodyFormat,
		&p.PhoneFormat, &p.SuccessPath, &p.MessageIDPath, &p.ErrorPath, &headers, &params, &success)
	if err != nil {
		return p, err
	}
	hs := map[string]any{}
	_ = json.Unmarshal(headers, &hs)
	p.Headers = map[string]string{}
	for k, v := range hs {
		p.Headers[k] = pyStr(v)
	}
	_ = json.Unmarshal(params, &p.Params)
	_ = json.Unmarshal(success, &p.SuccessValues)
	return p, nil
}

// TestSend sends one SMS through a provider with the given credentials (Platform → SMS → test), unless this
// server holds messages. ok, what to tell the admin, the provider's status and answer, and the request sent.
func TestSend(ctx context.Context, p Provider, hold, debug bool, secrets map[string]string, sender, to, message string) map[string]any {
	out := map[string]any{"status": nil, "response": "", "request": map[string]any{}}
	if debug && p.Name == demoProvider {
		out["ok"], out["message"] = true, "Sent to the test phone (/dev/phone)."
		return out
	}
	req, err := p.Build(secrets, sender, to, message)
	if err != nil {
		out["ok"], out["message"] = false, err.Error()
		return out
	}
	if hold {
		out["ok"], out["message"], out["request"] = false, Held, Preview(req, secrets)
		return out
	}
	res, raw, err := p.sendRaw(ctx, req)
	if err != nil {
		out["ok"], out["message"] = false, err.Error()
		return out
	}
	out["ok"], out["status"], out["response"], out["request"] = res.OK, res.Status, cut(raw, 1500), Preview(req, secrets)
	switch {
	case res.OK && res.MessageID != "":
		out["message"] = "Sent. The provider's message ID is " + res.MessageID + "."
	case res.OK:
		out["message"] = "Sent."
	default:
		out["message"] = res.Error
	}
	return out
}

// ---- reading a provider's example curl command -------------------------------------------------------------------

// shellSplit splits a command line as a POSIX shell does (Python's shlex.split).
func shellSplit(s string) ([]string, string) {
	var out []string
	var cur strings.Builder
	in := false // a word has started (even an empty quoted one)
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\\':
			if i+1 >= len(rs) {
				return nil, "No escaped character"
			}
			i++
			cur.WriteRune(rs[i])
			in = true
		case c == '\'':
			j := i + 1
			for j < len(rs) && rs[j] != '\'' {
				j++
			}
			if j >= len(rs) {
				return nil, "No closing quotation"
			}
			cur.WriteString(string(rs[i+1 : j]))
			i, in = j, true
		case c == '"':
			j := i + 1
			for ; j < len(rs) && rs[j] != '"'; j++ {
				if rs[j] == '\\' && j+1 < len(rs) && strings.ContainsRune("\\\"$`\n", rs[j+1]) {
					j++
				}
				cur.WriteRune(rs[j])
			}
			if j >= len(rs) {
				return nil, "No closing quotation"
			}
			i, in = j, true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(c)
			in = true
		}
	}
	if in {
		out = append(out, cur.String())
	}
	return out, ""
}

// parseQuery reads a=1&b=2 keeping blank values (Python's parse_qsl); the last of a repeated key wins.
func parseQuery(q string, into map[string]any) {
	for _, part := range strings.FieldsFunc(q, func(r rune) bool { return r == '&' || r == ';' }) {
		k, v, _ := strings.Cut(part, "=")
		k, err1 := url.QueryUnescape(k)
		v, err2 := url.QueryUnescape(v)
		if err1 == nil && err2 == nil && (k != "" || v != "") {
			into[k] = v
		}
	}
}

// ParseCurl reads a provider's example curl command into template fields; values stay as written, for the admin
// to swap for {{to}}, {{message}}, {{sender}} and {{secret.<key>}}. Returns the fields, or what's wrong.
func ParseCurl(command string) (map[string]any, string) {
	parts, problem := shellSplit(strings.ReplaceAll(command, "\\\n", " "))
	if problem != "" {
		return nil, "Couldn't read that command: " + problem + "."
	}
	if len(parts) == 0 || parts[0] != "curl" {
		return nil, "Paste a command that starts with curl."
	}
	method, address := "", ""
	headers := map[string]string{}
	var headerOrder []string
	var data []string
	isJSON, forceGet := false, false
	for i := 1; i < len(parts); {
		a, next := parts[i], ""
		if i+1 < len(parts) {
			next = parts[i+1]
		}
		switch {
		case a == "-X" || a == "--request":
			method, i = strings.ToUpper(next), i+2
		case a == "-H" || a == "--header":
			k, v, _ := strings.Cut(next, ":")
			k = strings.TrimSpace(k)
			if _, ok := headers[k]; !ok {
				headerOrder = append(headerOrder, k)
			}
			headers[k] = strings.TrimSpace(v)
			i += 2
		case a == "-d" || a == "--data" || a == "--data-raw" || a == "--data-binary" || a == "--data-urlencode":
			data, i = append(data, next), i+2
		case a == "--json":
			data, isJSON, i = append(data, next), true, i+2
		case a == "-G" || a == "--get":
			forceGet, i = true, i+1
		case a == "--url":
			address, i = next, i+2
		case strings.HasPrefix(a, "-"):
			switch a {
			case "-u", "--user", "-o", "--output", "-A", "--user-agent", "-e", "--referer":
				i += 2
			default:
				i++
			}
		default:
			address, i = a, i+1
		}
	}
	if address == "" {
		return nil, "No address found in that command."
	}
	params := map[string]any{}
	base, query := address, ""
	if q := strings.Index(address, "?"); q >= 0 {
		base, query = address[:q], address[q+1:]
		if h := strings.Index(query, "#"); h >= 0 {
			base, query = base+query[h:], query[:h]
		}
	}
	parseQuery(query, params)
	ctype := ""
	for _, k := range headerOrder {
		if strings.EqualFold(k, "content-type") && ctype == "" {
			ctype = headers[k]
		}
	}
	format := "form"
	if forceGet || (len(data) == 0 && (method == "" || method == "GET")) {
		format = "query"
	}
	if len(data) > 0 {
		joined := strings.Join(data, "&")
		if isJSON || strings.Contains(ctype, "json") || strings.HasPrefix(strings.TrimSpace(joined), "{") {
			var body map[string]any
			if json.Unmarshal([]byte(joined), &body) != nil {
				return nil, "The JSON body in that command isn't valid JSON."
			}
			for k, v := range body {
				params[k] = v
			}
			format = "json"
		} else {
			parseQuery(joined, params)
		}
	}
	kept := map[string]string{}
	for k, v := range headers {
		switch strings.ToLower(k) {
		case "content-type", "accept", "content-length":
		default:
			kept[k] = v
		}
	}
	if format == "query" {
		method = "GET"
	} else if method == "" {
		method = "POST"
	}
	return map[string]any{"method": method, "url": base, "headers": kept, "params": params, "body_format": format}, ""
}
