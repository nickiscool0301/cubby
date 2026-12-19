// Package httpapi wires routes and middleware around the auth, nodes and
// upload packages. Handlers are thin: parse, call a service, write JSON.
package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"cubby/internal/auth"
	"cubby/internal/blob"
	"cubby/internal/nodes"
	"cubby/internal/thumb"
	"cubby/internal/upload"
)

type Deps struct {
	Log          *zap.Logger
	PublicOrigin string
	Pool         *pgxpool.Pool
	Auth         *auth.Service
	Nodes        *nodes.Service
	Store        blob.Store
	Thumbs       *thumb.Generator
	Upload       *upload.Handler
}

type server struct{ Deps }

// New returns the full HTTP handler (routes + middleware).
func New(d Deps) http.Handler {
	s := &server{d}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/healthz", s.healthz)
	mux.HandleFunc("POST /api/auth/login", s.login)
	mux.HandleFunc("POST /api/auth/logout", s.logout)
	mux.HandleFunc("GET /api/me", auth.Require(s.me))

	mux.HandleFunc("GET /api/nodes/{id}", auth.Require(s.getNode))
	mux.HandleFunc("GET /api/nodes/{id}/children", auth.Require(s.children))
	mux.HandleFunc("GET /api/nodes/{id}/summary", auth.Require(s.summary))
	mux.HandleFunc("POST /api/folders", auth.Require(s.createFolder))
	mux.HandleFunc("PATCH /api/nodes/{id}", auth.Require(s.patchNode))
	mux.HandleFunc("DELETE /api/nodes/{id}", auth.Require(s.deleteNode))

	mux.HandleFunc("GET /api/files/{id}/content", auth.Require(s.content))
	mux.HandleFunc("GET /api/files/{id}/thumbnail", auth.Require(s.thumbnail))

	d.Upload.Register(mux) // enforces auth itself via auth.UserID

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint")
	})

	// Outermost first: request id, access log, panic recovery, CSRF, auth.
	var h http.Handler = mux
	h = d.Auth.Authenticate(h)
	h = auth.CSRF(d.PublicOrigin)(h)
	h = recoverer(d.Log)(h)
	h = accessLog(d.Log)(h)
	h = requestID(h)
	return h
}

type ctxKey struct{}

func requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		id := hex.EncodeToString(b)
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	})
}

// statusWriter records status and size for the access log. Unwrap lets
// http.ResponseController (flush, deadlines) reach the real writer.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func accessLog(log *zap.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			sw := &statusWriter{ResponseWriter: w}
			next.ServeHTTP(sw, r)
			id, _ := r.Context().Value(ctxKey{}).(string)
			log.Info("request",
				zap.String("id", id), zap.String("method", r.Method), zap.String("path", r.URL.Path),
				zap.Int("status", sw.status), zap.Int64("bytes", sw.bytes),
				zap.Duration("dur", time.Since(start)), zap.String("ip", auth.ClientIP(r)))
		})
	}
}

func recoverer(log *zap.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					if rec == http.ErrAbortHandler {
						panic(rec)
					}
					log.Error("panic", zap.Any("panic", rec), zap.ByteString("stack", debug.Stack()))
					writeError(w, http.StatusInternalServerError, "internal", "internal error")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}
