// Package payments moves money: M-Pesa prompts (Safaricom Daraja or Kopo Kopo), the providers' callbacks, payments
// made straight to a till or paybill (C2B), reconciling prompts whose callback never came, and fulfilment (what a
// payment buys: a customer's package, credit on their account, an ISP's Syltech invoice). apps/payments in Django.
//
// Every outcome is recorded exactly once, under a row lock, whether it arrives by callback, by status query, or
// twice. A receipt is unique, so a payment counts once. Money that arrived but couldn't be delivered stays visible
// (fulfil_error) and is retried; it is never dropped.
package payments

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"syltech/internal/keyring"
	"syltech/internal/messages"
)

// Error is a provider's refusal or failure. Message is safe to show: it never contains a secret.
type Error struct {
	Message, Code string
	Retryable     bool
}

func (e *Error) Error() string { return e.Message }

func fail(msg, code string, retry bool) *Error {
	return &Error{Message: msg, Code: code, Retryable: retry}
}

// one pooled client for every provider: connections are kept alive, every call has a hard limit
var client = &http.Client{
	Timeout: 10 * time.Second,
	Transport: &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		MaxIdleConns:        50, MaxIdleConnsPerHost: 20, IdleConnTimeout: 90 * time.Second,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

var (
	darajaBase = map[string]string{"sandbox": "https://sandbox.safaricom.co.ke", "production": "https://api.safaricom.co.ke"}
	k2Base     = map[string]string{"sandbox": "https://sandbox.kopokopo.com", "production": "https://api.kopokopo.com"}
)

// ---- the vault: decrypted secrets only in memory, only while payments flow ------------------------------------

const idle = 15 * time.Minute // no payment for this long: the decrypted copy is dropped

// Config is one gateway account (an ISP's, or Syltech's own when ISP is nil).
type Config struct {
	ID, Gateway, Env             string
	ISP                          *string
	Kind, Shortcode, Till, Label string // M-Pesa; Till is Kopo Kopo's till too
	Menu                         string // M-Pesa: the number customers pay from the menu (C2B)
	Version                      int
	enc                          [3]string // M-Pesa: consumer key, secret, passkey; Kopo Kopo: client id, secret, api key
}

func (c *Config) partyB() string {
	if c.Kind == "till" {
		return c.Till
	}
	return c.Shortcode
}

type entry struct {
	mu       sync.Mutex
	version  int
	secrets  [3]string
	used     time.Time
	token    string
	tokenExp time.Time
}

// Vault keeps decrypted credentials and access tokens for configs in use. A secret change bumps the config's
// version, so a stale copy is never used.
type Vault struct {
	Ring *keyring.Ring
	mu   sync.Mutex
	m    map[string]*entry
}

func (v *Vault) entry(ctx context.Context, c *Config) (*entry, error) {
	now := time.Now()
	v.mu.Lock()
	if v.m == nil {
		v.m = map[string]*entry{}
	}
	for k, e := range v.m {
		if now.Sub(e.used) > idle {
			delete(v.m, k)
		}
	}
	key := c.Gateway + ":" + c.ID
	e := v.m[key]
	if e != nil && e.version == c.Version {
		e.used = now
		v.mu.Unlock()
		return e, nil
	}
	v.mu.Unlock()
	var s [3]string
	for i, enc := range c.enc {
		if enc == "" {
			continue
		}
		plain, err := v.Ring.Decrypt(ctx, enc)
		if err != nil {
			return nil, fail("The payment keys can't be read. Enter them again in the payment settings.", "keys", false)
		}
		s[i] = plain
	}
	e = &entry{version: c.Version, secrets: s, used: now}
	v.mu.Lock()
	v.m[key] = e
	v.mu.Unlock()
	return e, nil
}

// token: the cached OAuth token, fetched once per config when needed (one fetch at a time per config).
func (v *Vault) token(ctx context.Context, c *Config, fetch func(context.Context, [3]string) (string, int, error)) (string, *entry, error) {
	e, err := v.entry(ctx, c)
	if err != nil {
		return "", nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.token == "" || time.Now().After(e.tokenExp) {
		tok, expires, err := fetch(ctx, e.secrets)
		if err != nil {
			return "", nil, err
		}
		e.token, e.tokenExp = tok, time.Now().Add(time.Duration(max(60, expires-120))*time.Second)
	}
	return e.token, e, nil
}

func (e *entry) drop() {
	e.mu.Lock()
	e.token = ""
	e.mu.Unlock()
}

// ---- HTTP -------------------------------------------------------------------------------------------------

func call(ctx context.Context, req *http.Request) (int, http.Header, map[string]any, error) {
	resp, err := client.Do(req.WithContext(ctx))
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	return resp.StatusCode, resp.Header, body, nil
}

func str(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case json.Number:
		return t.String()
	case bool:
		if t {
			return "True"
		}
		return "False"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// plain: letters and digits only. Safaricom accepts a reference with spaces or symbols but may never deliver
// the prompt to the phone.
func plain(text string, limit int, fallback string) string {
	var b strings.Builder
	for _, c := range text {
		if c < 128 && (c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			b.WriteRune(c)
		}
	}
	s := cut(b.String(), limit)
	if s == "" {
		return fallback
	}
	return s
}

// shillings: M-Pesa takes whole shillings (rounded half to even, as Decimal did).
func shillings(cents int64) int64 {
	whole, rem := cents/100, cents%100
	if rem > 50 || rem == 50 && whole%2 == 1 {
		whole++
	}
	return whole
}

// ---- Safaricom Daraja ----------------------------------------------------------------------------------------

func (v *Vault) darajaToken(ctx context.Context, c *Config) (string, *entry, error) {
	return v.token(ctx, c, func(ctx context.Context, s [3]string) (string, int, error) {
		req, _ := http.NewRequest("GET", darajaBase[c.Env]+"/oauth/v1/generate?grant_type=client_credentials", nil)
		req.SetBasicAuth(s[0], s[1])
		req.Header.Set("Accept", "application/json")
		status, _, body, err := call(ctx, req)
		switch {
		case err != nil:
			return "", 0, fail("Couldn't reach Safaricom. Try again in a moment.", "", true)
		case status == 400 || status == 401 || status == 403:
			return "", 0, fail("Safaricom rejected the consumer key or secret.", "bad_credentials", false)
		case status >= 500:
			return "", 0, fail("Safaricom is having problems. Try again shortly.", "", true)
		}
		tok := str(body["access_token"])
		if tok == "" {
			return "", 0, fail("Safaricom sent an unexpected reply to the login.", "", true)
		}
		exp, err := strconv.Atoi(str(body["expires_in"]))
		if err != nil {
			exp = 3599
		}
		return tok, exp, nil
	})
}

func (v *Vault) darajaPost(ctx context.Context, c *Config, path string, payload map[string]any) (map[string]any, error) {
	data, _ := json.Marshal(payload)
	for attempt := 1; attempt <= 2; attempt++ {
		tok, e, err := v.darajaToken(ctx, c)
		if err != nil {
			return nil, err
		}
		req, _ := http.NewRequest("POST", darajaBase[c.Env]+path, bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		status, _, body, err := call(ctx, req)
		if err != nil {
			return nil, fail("Couldn't reach Safaricom. Try again in a moment.", "", true)
		}
		if status == 401 && attempt == 1 { // the token expired early: refresh once
			e.drop()
			continue
		}
		if status >= 400 {
			msg := str(body["errorMessage"])
			if msg == "" {
				msg = fmt.Sprintf("Safaricom returned %d.", status)
			}
			code := str(body["errorCode"])
			if code == "" {
				code = strconv.Itoa(status)
			}
			return nil, fail(cut(msg, 200), code, status >= 500 || status == 429)
		}
		if body == nil {
			body = map[string]any{}
		}
		return body, nil
	}
	return nil, fail("Safaricom kept refusing the login token.", "token", false)
}

func (v *Vault) darajaPassword(ctx context.Context, c *Config, ts string) (string, error) {
	e, err := v.entry(ctx, c)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString([]byte(c.Shortcode + e.secrets[2] + ts)), nil
}

func nairobiStamp() string { return time.Now().In(messages.Nairobi).Format("20060102150405") }

// Prompt is what a provider needs to send the "enter your M-Pesa PIN" prompt.
type Prompt struct {
	Phone              string // 2547XXXXXXXX
	Cents              int64
	Reference, Purpose string
	CallbackURL        string
}

// stkPush returns (merchant request id, checkout request id).
func (v *Vault) stkPush(ctx context.Context, c *Config, p Prompt) (string, string, error) {
	ts := nairobiStamp()
	pw, err := v.darajaPassword(ctx, c, ts)
	if err != nil {
		return "", "", err
	}
	kind := "CustomerPayBillOnline"
	if c.Kind == "till" {
		kind = "CustomerBuyGoodsOnline"
	}
	ref := p.Reference
	if ref == "" {
		ref = c.Label
	}
	body, err := v.darajaPost(ctx, c, "/mpesa/stkpush/v1/processrequest", map[string]any{
		"BusinessShortCode": c.Shortcode, "Password": pw, "Timestamp": ts, "TransactionType": kind,
		"Amount": shillings(p.Cents), "PartyA": p.Phone, "PartyB": c.partyB(), "PhoneNumber": p.Phone,
		"CallBackURL": p.CallbackURL, "AccountReference": plain(ref, 12, "Syltech"),
		"TransactionDesc": plain(p.Purpose, 13, "Payment"),
	})
	if err != nil {
		return "", "", err
	}
	if str(body["ResponseCode"]) != "0" {
		desc := str(body["ResponseDescription"])
		if desc == "" {
			desc = "Safaricom didn't accept the request."
		}
		return "", "", fail(cut(desc, 200), str(body["ResponseCode"]), false)
	}
	checkout := str(body["CheckoutRequestID"])
	if checkout == "" {
		return "", "", fail("Safaricom didn't return a request ID.", "", false)
	}
	return str(body["MerchantRequestID"]), checkout, nil
}

// stkQuery asks Safaricom what happened to a prompt: (result code, description).
func (v *Vault) stkQuery(ctx context.Context, c *Config, checkout string) (string, string, error) {
	ts := nairobiStamp()
	pw, err := v.darajaPassword(ctx, c, ts)
	if err != nil {
		return "", "", err
	}
	body, err := v.darajaPost(ctx, c, "/mpesa/stkpushquery/v1/query", map[string]any{
		"BusinessShortCode": c.Shortcode, "Password": pw, "Timestamp": ts, "CheckoutRequestID": checkout})
	if err != nil {
		return "", "", err
	}
	return str(body["ResultCode"]), str(body["ResultDesc"]), nil
}

var resultText = map[string]string{
	"0":          "Paid",
	"1":          "Not enough money in the M-Pesa account.",
	"1032":       "The customer cancelled the prompt.",
	"1037":       "The phone couldn't be reached (off, no signal or no response in time).",
	"2001":       "Wrong M-Pesa PIN.",
	"1019":       "The prompt expired before it was completed.",
	"1025":       "M-Pesa couldn't send the prompt. Try again.",
	"1001":       "The customer already has a payment in progress. Try again in a minute.",
	"timeout":    "No answer from the payment provider.",
	"no_payment": "No payment arrived at the till/paybill in time. If you paid, show the M-Pesa message to the provider.",
}

func ResultText(code, desc string) string {
	if t, ok := resultText[code]; ok {
		return t
	}
	if desc != "" {
		return desc
	}
	return "M-Pesa error " + code + "."
}

// ---- Kopo Kopo -------------------------------------------------------------------------------------------

func (v *Vault) k2Token(ctx context.Context, c *Config) (string, *entry, error) {
	return v.token(ctx, c, func(ctx context.Context, s [3]string) (string, int, error) {
		form := url.Values{"client_id": {s[0]}, "client_secret": {s[1]}, "grant_type": {"client_credentials"}}
		req, _ := http.NewRequest("POST", k2Base[c.Env]+"/oauth/token", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "Syltech/1.0")
		status, _, body, err := call(ctx, req)
		switch {
		case err != nil:
			return "", 0, fail("Couldn't reach Kopo Kopo. Try again in a moment.", "", true)
		case status == 400 || status == 401 || status == 403:
			return "", 0, fail("Kopo Kopo rejected the client ID or secret.", "bad_credentials", false)
		case status >= 500:
			return "", 0, fail("Kopo Kopo is having problems. Try again shortly.", "", true)
		}
		tok := str(body["access_token"])
		if tok == "" {
			tok = str(body["accessToken"])
		}
		if tok == "" {
			return "", 0, fail("Kopo Kopo sent an unexpected reply to the login.", "", true)
		}
		exp, err := strconv.Atoi(str(body["expires_in"]))
		if err != nil {
			if exp, err = strconv.Atoi(str(body["expiresIn"])); err != nil {
				exp = 3600
			}
		}
		return tok, exp, nil
	})
}

// k2Push sends the prompt; Kopo Kopo's id for it is the payment request's URL.
func (v *Vault) k2Push(ctx context.Context, c *Config, p Prompt) (string, error) {
	data, _ := json.Marshal(map[string]any{
		"payment_channel": "M-PESA STK Push", "till_number": c.Till,
		"subscriber": map[string]string{"phone_number": "+" + p.Phone},
		"amount":     map[string]string{"currency": "KES", "value": strconv.FormatInt(shillings(p.Cents), 10)},
		"metadata":   map[string]string{"reference": cut(p.Reference, 40), "notes": cut(p.Purpose, 60)},
		"_links":     map[string]string{"callback_url": p.CallbackURL},
	})
	for attempt := 1; attempt <= 2; attempt++ {
		tok, e, err := v.k2Token(ctx, c)
		if err != nil {
			return "", err
		}
		req, _ := http.NewRequest("POST", k2Base[c.Env]+"/api/v2/incoming_payments", bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		status, hdr, body, err := call(ctx, req)
		if err != nil {
			return "", fail("Couldn't reach Kopo Kopo. Try again in a moment.", "", true)
		}
		if status == 401 && attempt == 1 {
			e.drop()
			continue
		}
		if status == 201 && hdr.Get("Location") != "" {
			return hdr.Get("Location"), nil
		}
		msg := str(body["error_message"])
		if msg == "" {
			msg = str(body["message"])
		}
		if msg == "" {
			msg = fmt.Sprintf("Kopo Kopo returned %d.", status)
		}
		return "", fail(cut(msg, 200), strconv.Itoa(status), status >= 500 || status == 429)
	}
	return "", fail("Kopo Kopo kept refusing the login token.", "token", false)
}

// k2Status reads a payment request (its data.attributes). Our token only ever goes to Kopo Kopo itself.
func (v *Vault) k2Status(ctx context.Context, c *Config, location string) (map[string]any, error) {
	if !strings.HasPrefix(location, k2Base[c.Env]+"/") {
		return nil, fail("Unexpected payment URL.", "bad_location", false)
	}
	tok, _, err := v.k2Token(ctx, c)
	if err != nil {
		return nil, err
	}
	req, _ := http.NewRequest("GET", location, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	status, _, body, err := call(ctx, req)
	if err != nil {
		return nil, fail("Couldn't reach Kopo Kopo.", "", true)
	}
	if status >= 400 {
		return nil, fail(fmt.Sprintf("Kopo Kopo returned %d.", status), strconv.Itoa(status), status >= 500)
	}
	data, _ := body["data"].(map[string]any)
	attrs, _ := data["attributes"].(map[string]any)
	if attrs == nil {
		attrs = map[string]any{}
	}
	return attrs, nil
}

// k2Signed: X-KopoKopo-Signature is the hex HMAC-SHA256 of the raw body, keyed by the client secret or the API key
// (Kopo Kopo's docs name both; both are secrets we hold).
func (v *Vault) k2Signed(ctx context.Context, c *Config, body []byte, signature string) bool {
	signature = strings.TrimSpace(signature)
	if signature == "" {
		return false
	}
	e, err := v.entry(ctx, c)
	if err != nil {
		return false
	}
	for _, key := range []string{e.secrets[1], e.secrets[2]} {
		if key == "" {
			continue
		}
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write(body)
		if hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(signature)) {
			return true
		}
	}
	return false
}

// k2Outcome: (code, description, meta) in Daraja's terms; code "0" is paid, "" still pending.
func k2Outcome(attrs map[string]any) (string, string, map[string]any) {
	event, _ := attrs["event"].(map[string]any)
	resource, _ := event["resource"].(map[string]any)
	switch str(attrs["status"]) {
	case "Success":
		return "0", "Paid", map[string]any{"MpesaReceiptNumber": resource["reference"], "Amount": resource["amount"]}
	case "Failed":
		desc := "Payment failed."
		switch e := event["errors"].(type) {
		case []any:
			parts := make([]string, len(e))
			for i, x := range e {
				parts[i] = str(x)
			}
			desc = strings.Join(parts, "; ")
		case nil:
		default:
			if s := str(e); s != "" {
				desc = s
			}
		}
		return "k2_failed", cut(desc, 200), map[string]any{}
	}
	return "", "", nil
}

var errHeld = errors.New("held")
