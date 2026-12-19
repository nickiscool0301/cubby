package auth

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

type ctxKey struct{}

// UserID returns the authenticated user for a request (set by Authenticate).
func UserID(r *http.Request) (uuid.UUID, bool) {
	id, ok := r.Context().Value(ctxKey{}).(uuid.UUID)
	return id, ok
}

// Authenticate attaches the user to the request context if the session cookie
// is valid. It never rejects: handlers decide via Require / UserID, because
// login and healthz are public.
func (s *Service) Authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(CookieName); err == nil && c.Value != "" {
			if id, ok := s.userFromToken(r.Context(), c.Value); ok {
				r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, id))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Require rejects unauthenticated requests with 401.
func Require(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := UserID(r); !ok {
			writeErr(w, http.StatusUnauthorized, "unauthenticated", "login required")
			return
		}
		next(w, r)
	}
}

// CSRF is the second layer behind SameSite=Lax: state-changing requests must
// carry a custom header (which cross-site forms and simple requests cannot
// set) and, when the browser sends an Origin, it must be ours. Origin is
// allowed to be absent for non-browser clients; the header is always required.
func CSRF(publicOrigin string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
			default:
				if r.Header.Get("X-Cubby-CSRF") != "1" {
					writeErr(w, http.StatusForbidden, "csrf", "missing X-Cubby-CSRF header")
					return
				}
				if o := r.Header.Get("Origin"); o != "" && o != publicOrigin {
					writeErr(w, http.StatusForbidden, "csrf", "origin not allowed")
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ClientIP: the server is only reachable through the Caddy proxy, which sets
// X-Forwarded-For; fall back to the socket address for direct access.
func ClientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": msg})
}
