package httpapi

import (
	"net/http"
	"strings"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"cubby/internal/auth"
	"cubby/internal/db"
	"cubby/internal/nodes"
)

type userJSON struct {
	ID       uuid.UUID `json:"id"`
	Username string    `json:"username"`
	IsAdmin  bool      `json:"is_admin"`
}

func toUserJSON(u db.User) userJSON { return userJSON{u.ID, u.Username, u.IsAdmin} }

func (s *server) healthz(w http.ResponseWriter, r *http.Request) {
	if err := s.Pool.Ping(r.Context()); err != nil {
		s.Log.Error("healthz db", zap.Error(err))
		writeError(w, http.StatusServiceUnavailable, "db_unavailable", "database unavailable")
		return
	}
	if err := s.Store.CheckMarker(); err != nil {
		writeError(w, http.StatusServiceUnavailable, "storage_unavailable", "storage volume is not available")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	var body struct{ Username, Password string }
	if !decode(w, r, &body) {
		return
	}
	if !s.Auth.Limiter.Allow(auth.ClientIP(r), strings.ToLower(body.Username)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many login attempts, try again later")
		return
	}
	u, token, err := s.Auth.Login(r.Context(), body.Username, body.Password)
	if err == auth.ErrInvalidCredentials {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
		return
	}
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	http.SetCookie(w, s.Auth.Cookie(token))
	writeJSON(w, http.StatusOK, map[string]any{"user": toUserJSON(u)})
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(auth.CookieName); err == nil {
		if err := s.Auth.Logout(r.Context(), c.Value); err != nil {
			s.Log.Warn("logout", zap.Error(err))
		}
	}
	http.SetCookie(w, s.Auth.ClearCookie())
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) me(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserID(r)
	u, err := s.Auth.GetUser(r.Context(), uid)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	spaces, err := s.Nodes.Spaces(r.Context(), uid)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": toUserJSON(u), "spaces": spaces})
}

func (s *server) getNode(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserID(r)
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	n, path, err := s.Nodes.GetWithPath(r.Context(), uid, id)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"node": n, "path": path})
}

func (s *server) children(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserID(r)
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	items, err := s.Nodes.Children(r.Context(), uid, id)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *server) summary(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserID(r)
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	items, bytes, err := s.Nodes.Summary(r.Context(), uid, id)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"items": items, "bytes": bytes})
}

func (s *server) createFolder(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserID(r)
	var body struct {
		ParentID   uuid.UUID `json:"parent_id"`
		Name       string    `json:"name"`
		OnConflict string    `json:"on_conflict"`
	}
	if !decode(w, r, &body) {
		return
	}
	policy, err := nodes.ParsePolicy(body.OnConflict)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	n, err := s.Nodes.CreateFolder(r.Context(), uid, body.ParentID, body.Name, policy)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, n)
}

func (s *server) patchNode(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserID(r)
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Name       *string    `json:"name"`
		ParentID   *uuid.UUID `json:"parent_id"`
		OnConflict string     `json:"on_conflict"`
	}
	if !decode(w, r, &body) {
		return
	}
	policy, err := nodes.ParsePolicy(body.OnConflict)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	n, err := s.Nodes.Update(r.Context(), uid, id, nodes.UpdateParams{Name: body.Name, ParentID: body.ParentID, Policy: policy})
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, n)
}

func (s *server) deleteNode(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserID(r)
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Nodes.Delete(r.Context(), uid, id); err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
