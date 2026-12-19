package api

// Signed links (invitations, password resets) in Django's signing format, so links already sent keep working:
// base64(JSON, zlib-compressed when smaller, then marked with a leading ".") : base62 timestamp : HMAC-SHA256,
// with the key derived from the salt and DJANGO_SECRET_KEY. Nothing is stored; the link carries what it needs.

import (
	"bytes"
	"compress/zlib"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"io"
	"strings"
	"time"
)

const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

func b62encode(n int64) string {
	if n == 0 {
		return "0"
	}
	var out []byte
	for n > 0 {
		out = append([]byte{base62[n%62]}, out...)
		n /= 62
	}
	return string(out)
}

func b62decode(s string) (int64, bool) {
	var n int64
	if s == "" || len(s) > 11 {
		return 0, false
	}
	for _, c := range s {
		i := strings.IndexRune(base62, c)
		if i < 0 {
			return 0, false
		}
		n = n*62 + int64(i)
	}
	return n, true
}

func (s *Server) signature(salt, value string) string {
	k := sha256.Sum256([]byte(salt + "signer" + s.Cfg.SecretKey))
	mac := hmac.New(sha256.New, k[:])
	mac.Write([]byte(value))
	return b64.EncodeToString(mac.Sum(nil))
}

// signObject signs a small object (Django's signing.dumps with compress=True).
func (s *Server) signObject(salt string, obj any) string {
	data, _ := json.Marshal(obj)
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	_, _ = w.Write(data)
	_ = w.Close()
	enc := b64.EncodeToString(data)
	if z.Len() < len(data)-1 {
		enc = "." + b64.EncodeToString(z.Bytes())
	}
	value := enc + ":" + b62encode(time.Now().Unix())
	return value + ":" + s.signature(salt, value)
}

// readObject checks a signed link and its age, and decodes it into v.
func (s *Server) readObject(salt, token string, maxAge time.Duration, v any) bool {
	if len(token) > 2048 {
		return false
	}
	i := strings.LastIndexByte(token, ':')
	if i < 0 {
		return false
	}
	value, sig := token[:i], token[i+1:]
	if !hmac.Equal([]byte(sig), []byte(s.signature(salt, value))) {
		return false
	}
	j := strings.LastIndexByte(value, ':')
	if j < 0 {
		return false
	}
	ts, ok := b62decode(value[j+1:])
	if !ok || time.Since(time.Unix(ts, 0)) > maxAge {
		return false
	}
	enc := value[:j]
	compressed := strings.HasPrefix(enc, ".")
	data, err := b64.DecodeString(strings.TrimPrefix(enc, "."))
	if err != nil {
		return false
	}
	if compressed {
		zr, err := zlib.NewReader(bytes.NewReader(data))
		if err != nil {
			return false
		}
		data, err = io.ReadAll(io.LimitReader(zr, 16<<10)) // a signed link is tiny; never inflate more
		if err != nil {
			return false
		}
	}
	return json.Unmarshal(data, v) == nil
}
