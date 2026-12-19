package api

// The payment providers' callbacks (apps/payments/api.py). Each address carries an unguessable token; the result is
// recorded exactly once, so a provider retrying, or a callback racing the status check, changes nothing.

import (
	"io"
	"net/http"

	"syltech/internal/payments"
)

var accepted = map[string]any{"ResultCode": 0, "ResultDesc": "Accepted"}

func (r *Request) raw() ([]byte, error) {
	b, err := io.ReadAll(http.MaxBytesReader(r.W, r.Body, 64<<10))
	if err != nil {
		return nil, Fail(413, "too_large", "That's too much data.")
	}
	return b, nil
}

func (s *Server) paymentRoutes() {
	if s.Pay == nil {
		return
	}
	// Safaricom: always acknowledge; a non-zero answer only makes it retry
	s.handle("POST /payments/mpesa/callback/{token}", public, func(r *Request) (int, any, error) {
		token := r.PathValue("token")
		raw, err := r.raw()
		if err != nil || len(token) > 40 {
			return 200, accepted, nil
		}
		return 200, accepted, s.Pay.MpesaCallback(r.Context(), token, payments.Decode(raw))
	})
	// Kopo Kopo signs its callbacks; anything unsigned or not ours is refused
	s.handle("POST /payments/kopokopo/callback/{token}", public, func(r *Request) (int, any, error) {
		token := r.PathValue("token")
		raw, err := r.raw()
		if err != nil || len(token) > 40 {
			return 401, map[string]bool{"ok": false}, nil
		}
		ok, err := s.Pay.KopoKopoCallback(r.Context(), token, raw, r.Header.Get("X-KopoKopo-Signature"))
		if err != nil {
			return 0, nil, err
		}
		if !ok {
			return 401, map[string]bool{"ok": false}, nil
		}
		return 200, map[string]bool{"ok": true}, nil
	})
	// payments made straight to a till or paybill ("/pay": Safaricom refuses callback paths containing "mpesa")
	s.handle("POST /pay/c2b/{token}/confirm", public, func(r *Request) (int, any, error) {
		token := r.PathValue("token")
		raw, err := r.raw()
		if err != nil || len(token) > 40 {
			return 200, accepted, nil
		}
		return 200, accepted, s.Pay.C2B(r.Context(), token, payments.Decode(raw))
	})
	// only called if Safaricom turned validation on: never turn a customer away (unknown accounts wait for the ISP)
	s.handle("POST /pay/c2b/{token}/validate", public, func(r *Request) (int, any, error) {
		return 200, accepted, nil
	})
}
