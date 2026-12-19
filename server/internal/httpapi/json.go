package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"cubby/internal/blob"
	"cubby/internal/nodes"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"code": code, "message": msg})
}

// decode reads a small JSON body (1 MiB cap; file bytes never come through here).
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return false
	}
	return true
}

// pathID parses {id}; a malformed id is just "not found".
func pathID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "not found")
		return uuid.Nil, false
	}
	return id, true
}

// writeServiceError maps service errors to the API's error codes.
func (s *server) writeServiceError(w http.ResponseWriter, r *http.Request, err error) {
	var ce *nodes.ConflictError
	switch {
	case errors.Is(err, nodes.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "not found")
	case errors.As(err, &ce):
		body := map[string]any{"code": "name_conflict", "message": "an item with that name already exists"}
		if ce.Existing.ID != uuid.Nil {
			body["existing"] = ce.Existing
		}
		writeJSON(w, http.StatusConflict, body)
	case errors.Is(err, nodes.ErrInvalidMove):
		writeError(w, http.StatusBadRequest, "invalid_move", err.Error())
	case errors.Is(err, nodes.ErrCannotDeleteRoot):
		writeError(w, http.StatusBadRequest, "cannot_delete_root", err.Error())
	case errors.Is(err, nodes.ErrNotFolder):
		writeError(w, http.StatusBadRequest, "not_a_folder", err.Error())
	case errors.Is(err, nodes.ErrInvalidName):
		writeError(w, http.StatusBadRequest, "invalid_name", err.Error())
	case errors.Is(err, nodes.ErrInvalidPolicy):
		writeError(w, http.StatusBadRequest, "invalid_on_conflict", err.Error())
	case errors.Is(err, blob.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, "storage_unavailable", "storage volume is not available")
	default:
		s.Log.Error("request failed", zap.String("path", r.URL.Path), zap.Error(err))
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}
