package fernet

import "testing"

// Made with Python: Fernet(b"...").encrypt(b"hello router")
const (
	pyKey   = "cw_0x689RpI-jtRR7oE8h_eQsKImvJapLeSbXpwF4e4="
	pyToken = "gAAAAABrJZqPPDowWbmSv-iaInJqdaJqN5gHfcsh8Ls3BoC4ktyqsnJUz5uNKrpQyo-NC5W3Smzmee9ln9sCVKzuvOXzEuIY2Q=="
)

func TestDecryptsPythonToken(t *testing.T) {
	ks, err := Parse(pyKey)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ks.Decrypt(pyToken)
	if err != nil || got != "hello router" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestRoundTripAndRotation(t *testing.T) {
	old, _ := Parse(pyKey)
	tok, err := old.Encrypt("secret")
	if err != nil {
		t.Fatal(err)
	}
	both, _ := Parse("Zx8SBHzZp-K9Tb0yX7uPZc2dGOGRWdYc4Sfm3iUnhw0=," + pyKey) // new key first, old still reads
	if got, err := both.Decrypt(tok); err != nil || got != "secret" {
		t.Fatalf("got %q, %v", got, err)
	}
	other, _ := Parse("Zx8SBHzZp-K9Tb0yX7uPZc2dGOGRWdYc4Sfm3iUnhw0=")
	if _, err := other.Decrypt(tok); err != ErrInvalid {
		t.Fatalf("a wrong key must fail, got %v", err)
	}
}
