package api

// Passwords (Django's hashers and validators, so every existing password keeps working).
//
// Hashes are Argon2id at the strength Django used (100 MB, 2 passes, 8 lanes): the memory is the point, it makes
// guessing on stolen hashes expensive, so it isn't lowered. Instead one hash runs at a time (s.hashes); its 8 lanes
// already run in parallel on every CPU, so a burst of sign-ins queues for a fraction of a second each instead of
// multiplying the memory. Older PBKDF2 hashes still verify and are upgraded
// to Argon2id at the next sign-in. An unknown email costs the same time as a wrong password.

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"fmt"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/crypto/argon2"
)

const (
	argonTime    = 2
	argonMemory  = 102400 // KiB
	argonThreads = 8
	argonKeyLen  = 32
)

var std = base64.RawStdEncoding

// hashPassword makes a Django-format Argon2id hash, one at a time (see above).
func (s *Server) hashPassword(ctx context.Context, password string) (string, error) {
	if err := s.slot(ctx); err != nil {
		return "", err
	}
	defer s.release()
	return HashPassword(password)
}

// HashPassword makes a Django-format Argon2id hash (also used by `syld account`, outside the server).
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("argon2$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", argonMemory, argonTime, argonThreads,
		std.EncodeToString(salt), std.EncodeToString(key)), nil
}

func (s *Server) slot(ctx context.Context) error {
	select {
	case s.hashes <- struct{}{}:
		return nil
	case <-ctx.Done():
		return Fail(503, "busy", "We're busy for a moment. Please try again.")
	}
}

// release frees the slot and hands the hash's ~100 MB back to the system at once. Go would otherwise keep it
// reserved for the next hash; sign-ins are rare, so an idle syld stays small. With so little else on the heap this
// costs about a millisecond, and it runs after the answer is on its way.
func (s *Server) release() {
	<-s.hashes
	go debug.FreeOSMemory()
}

// checkPassword reports whether the password matches, and whether the hash should be upgraded.
func (s *Server) checkPassword(ctx context.Context, password, encoded string) (ok, upgrade bool, err error) {
	algo, rest, _ := strings.Cut(encoded, "$")
	switch algo {
	case "argon2":
		// argon2id$v=19$m=102400,t=2,p=8$salt$hash
		parts := strings.Split(rest, "$")
		if len(parts) != 5 || parts[0] != "argon2id" {
			return false, false, nil
		}
		var m, t uint32
		var p uint8
		for _, kv := range strings.Split(parts[2], ",") {
			k, v, _ := strings.Cut(kv, "=")
			n, err := strconv.ParseUint(v, 10, 32)
			if err != nil {
				return false, false, nil
			}
			switch k {
			case "m":
				m = uint32(n)
			case "t":
				t = uint32(n)
			case "p":
				p = uint8(n)
			}
		}
		salt, err1 := std.DecodeString(parts[3])
		want, err2 := std.DecodeString(parts[4])
		if err1 != nil || err2 != nil || m == 0 || t == 0 || p == 0 || m > 1<<20 || t > 20 {
			return false, false, nil
		}
		if err := s.slot(ctx); err != nil {
			return false, false, err
		}
		got := argon2.IDKey([]byte(password), salt, t, m, p, uint32(len(want)))
		s.release()
		ok := subtle.ConstantTimeCompare(got, want) == 1
		return ok, ok && (m != argonMemory || t != argonTime || p != argonThreads), nil
	case "pbkdf2_sha256":
		parts := strings.Split(rest, "$")
		if len(parts) != 3 {
			return false, false, nil
		}
		iter, err := strconv.Atoi(parts[0])
		if err != nil || iter < 1 || iter > 10_000_000 {
			return false, false, nil
		}
		want, err := base64.StdEncoding.DecodeString(parts[2])
		if err != nil {
			return false, false, nil
		}
		got, err := pbkdf2.Key(sha256.New, password, []byte(parts[1]), iter, len(want))
		if err != nil {
			return false, false, nil
		}
		ok := subtle.ConstantTimeCompare(got, want) == 1
		return ok, ok, nil
	}
	return false, false, nil // unusable ("!...") or unknown
}

// dummyHash is checked when there's no such account, so both answers take the same time.
var dummyHash = sync.OnceValue(func() string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	return fmt.Sprintf("argon2$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", argonMemory, argonTime, argonThreads,
		std.EncodeToString(salt), std.EncodeToString(make([]byte, argonKeyLen)))
})

func usable(encoded string) bool { return encoded != "" && !strings.HasPrefix(encoded, "!") }

// ---- validators (the same four rules and messages as before) ---------------------------------------------

//go:embed common-passwords.txt.gz
var commonGz []byte

// common is Django's list of 20,000 common passwords, sorted, read once.
var common = sync.OnceValue(func() []string {
	zr, err := gzip.NewReader(bytes.NewReader(commonGz))
	if err != nil {
		panic(err)
	}
	var out []string
	sc := bufio.NewScanner(zr)
	for sc.Scan() {
		if w := strings.TrimSpace(sc.Text()); w != "" {
			out = append(out, w)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
})

func isCommon(p string) bool {
	_, found := slices.BinarySearch(common(), strings.ToLower(strings.TrimSpace(p)))
	return found
}

func isNumeric(p string) bool {
	if p == "" {
		return false
	}
	for _, r := range p {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

var nonWord = regexp.MustCompile(`[^\p{L}\p{N}_]+`)

// quickRatio is Python's SequenceMatcher.quick_ratio: shared characters (as multisets) over total length.
func quickRatio(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	if len(ra)+len(rb) == 0 {
		return 1
	}
	avail := map[rune]int{}
	for _, c := range rb {
		avail[c]++
	}
	matches := 0
	for _, c := range ra {
		if avail[c] > 0 {
			avail[c]--
			matches++
		}
	}
	return 2 * float64(matches) / float64(len(ra)+len(rb))
}

// tooSimilar: the password resembles one of the person's own details (name, email, or their parts).
func tooSimilar(password string, attrs [][2]string) (string, bool) {
	pw := strings.ToLower(password)
	pwLen := len([]rune(pw))
	for _, a := range attrs {
		v := strings.ToLower(a[1])
		if v == "" {
			continue
		}
		for _, part := range append(nonWord.Split(v, -1), v) {
			n := len([]rune(part))
			if pwLen >= 10*n && float64(n) < 0.7/2*float64(pwLen) {
				continue // far longer than the part: can't be similar
			}
			if quickRatio(pw, part) >= 0.7 {
				return a[0], true
			}
		}
	}
	return "", false
}

// passwordProblems: what's wrong with a new password, in Django's words (empty when it's fine). attrs are
// (name, value) pairs of the person's details, e.g. {"email", "jane@example.com"}.
func passwordProblems(password string, attrs [][2]string) []string {
	var out []string
	if name, bad := tooSimilar(password, attrs); bad {
		out = append(out, "The password is too similar to the "+name+".")
	}
	if len([]rune(password)) < 8 {
		out = append(out, "This password is too short. It must contain at least 8 characters.")
	}
	if isCommon(password) {
		out = append(out, "This password is too common.")
	}
	if isNumeric(password) {
		out = append(out, "This password is entirely numeric.")
	}
	return out
}

// weak is the error for a password that breaks the rules.
func weak(problems []string, field bool) *Error {
	e := Fail(400, "weak_password", strings.Join(problems, " "))
	if field {
		e.Details = map[string]any{"field": "password"}
	}
	return e
}
