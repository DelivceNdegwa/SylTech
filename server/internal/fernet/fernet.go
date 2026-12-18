// Package fernet reads and writes Fernet tokens (the format of Python's cryptography.fernet), so Go can open the
// secrets Django stored. A Keys value is a MultiFernet: the first key encrypts, every key decrypts.
package fernet

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"time"
)

const version = 0x80

var ErrInvalid = errors.New("fernet: invalid token")

type key struct{ sign, enc []byte }

type Keys []key

// Parse reads FIELD_ENCRYPTION_KEY: one or more url-safe base64 keys separated by commas.
func Parse(list string) (Keys, error) {
	var out Keys
	for _, s := range strings.Split(list, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		raw, err := base64.URLEncoding.DecodeString(s)
		if err != nil || len(raw) != 32 {
			return nil, errors.New("fernet: a key must be 32 bytes of url-safe base64")
		}
		out = append(out, key{sign: raw[:16], enc: raw[16:]})
	}
	if len(out) == 0 {
		return nil, errors.New("fernet: no key")
	}
	return out, nil
}

func (ks Keys) Decrypt(token string) (string, error) {
	raw, err := base64.URLEncoding.DecodeString(token)
	if err != nil || len(raw) < 1+8+16+16+32 || raw[0] != version {
		return "", ErrInvalid
	}
	body, mac := raw[:len(raw)-32], raw[len(raw)-32:]
	for _, k := range ks {
		h := hmac.New(sha256.New, k.sign)
		h.Write(body)
		if !hmac.Equal(h.Sum(nil), mac) {
			continue
		}
		iv, ct := body[9:25], body[25:]
		if len(ct) == 0 || len(ct)%aes.BlockSize != 0 {
			return "", ErrInvalid
		}
		block, _ := aes.NewCipher(k.enc)
		pt := make([]byte, len(ct))
		cipher.NewCBCDecrypter(block, iv).CryptBlocks(pt, ct)
		n := int(pt[len(pt)-1])
		if n == 0 || n > aes.BlockSize || n > len(pt) {
			return "", ErrInvalid
		}
		for _, b := range pt[len(pt)-n:] {
			if int(b) != n {
				return "", ErrInvalid
			}
		}
		return string(pt[:len(pt)-n]), nil
	}
	return "", ErrInvalid
}

func (ks Keys) Encrypt(plain string) (string, error) {
	k := ks[0]
	iv := make([]byte, 16)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	n := aes.BlockSize - len(plain)%aes.BlockSize
	pt := append([]byte(plain), make([]byte, n)...)
	for i := len(plain); i < len(pt); i++ {
		pt[i] = byte(n)
	}
	block, _ := aes.NewCipher(k.enc)
	ct := make([]byte, len(pt))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, pt)
	body := make([]byte, 0, 25+len(ct)+32)
	body = append(body, version)
	body = binary.BigEndian.AppendUint64(body, uint64(time.Now().Unix()))
	body = append(body, iv...)
	body = append(body, ct...)
	h := hmac.New(sha256.New, k.sign)
	h.Write(body)
	return base64.URLEncoding.EncodeToString(h.Sum(body)), nil
}
