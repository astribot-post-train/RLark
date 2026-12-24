package iam

import (
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
)

// bearer is the token of an Authorization header.
func bearer(header string) (string, bool) {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	return parts[1], true
}

// clientIP is the address audit records and the login backoff key on. The
// service sits behind the console's nginx in every supported deployment, which
// sets X-Real-IP on every request it sends here; the socket address is only
// the fallback for direct calls.
func clientIP(r *http.Request) string {
	if real := strings.TrimSpace(r.Header.Get("X-Real-IP")); net.ParseIP(real) != nil {
		return real
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

// decodeJSON reads the body of a console call.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if httpjson.Decode(w, r, 1<<20, dst) != nil {
		return errInvalidRequest
	}
	return nil
}

// refusal is why a call is not done: the status and the message it is answered with.
type refusal struct {
	status  int
	message string
}

func (r *refusal) Error() string { return r.message }

var (
	errInvalidRequest = &refusal{http.StatusBadRequest, "invalid request"}
	errInvalidUser    = &refusal{http.StatusBadRequest, "invalid user data"}
	errShortPassword  = &refusal{http.StatusBadRequest, "password must be at least 8 characters"}
	errUnauthorized   = &refusal{http.StatusUnauthorized, "unauthorized"}
	errForbidden      = &refusal{http.StatusForbidden, "forbidden"}
	errUnavailable    = &refusal{http.StatusServiceUnavailable, "service unavailable"}
)

// refusalOf is the refusal an error is; any other error is the store's, which could not be asked.
func refusalOf(err error) *refusal {
	if refused, ok := errors.AsType[*refusal](err); ok {
		return refused
	}
	return errUnavailable
}

// answered serves a console call, which answers the request itself or returns why it does not.
func answered(call func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := call(w, r); err != nil {
			refused := refusalOf(err)
			httpjson.Write(w, refused.status, map[string]string{"error": refused.message})
		}
	}
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}
