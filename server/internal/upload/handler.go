package upload

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

type Handler struct {
	svc         *Service
	currentUser func(*http.Request) (uuid.UUID, bool)
	log         *zap.Logger
}

func NewHandler(s *Service, currentUser func(*http.Request) (uuid.UUID, bool), log *zap.Logger) *Handler {
	return &Handler{svc: s, currentUser: currentUser, log: log}
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/uploads", h.auth(h.init))
	mux.HandleFunc("PUT /api/uploads/{id}/parts/{n}", h.auth(h.part))
	mux.HandleFunc("GET /api/uploads/{id}", h.auth(h.status))
	mux.HandleFunc("POST /api/uploads/{id}/complete", h.auth(h.complete))
	mux.HandleFunc("DELETE /api/uploads/{id}", h.auth(h.abort))
}

type userHandler func(w http.ResponseWriter, r *http.Request, user uuid.UUID)

func (h *Handler) auth(next userHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := h.currentUser(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, errBody{Code: "unauthenticated", Message: "login required"})
			return
		}
		next(w, r, user)
	}
}

func (h *Handler) init(w http.ResponseWriter, r *http.Request, user uuid.UUID) {
	var body struct {
		ParentID   uuid.UUID      `json:"parent_id"`
		Name       string         `json:"name"`
		Size       int64          `json:"size"`
		OnConflict ConflictPolicy `json:"on_conflict"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		h.fail(w, newErr(http.StatusBadRequest, "invalid_body", "invalid JSON body"))
		return
	}
	res, err := h.svc.Init(r.Context(), user, InitRequest{ParentID: body.ParentID, Name: body.Name, Size: body.Size, OnConflict: body.OnConflict})
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"upload_id": res.UploadID, "part_size": res.PartSize, "part_count": res.PartCount,
	})
}

func (h *Handler) part(w http.ResponseWriter, r *http.Request, user uuid.UUID) {
	id, ok := pathID(r)
	if !ok {
		h.fail(w, errNotFound)
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		h.fail(w, newErr(http.StatusBadRequest, "invalid_part", "part number must be an integer"))
		return
	}
	err = h.svc.PutPart(r.Context(), user, id, n, r.ContentLength, r.Header.Get("X-Part-SHA256"), r.Body)
	if err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) status(w http.ResponseWriter, r *http.Request, user uuid.UUID) {
	id, ok := pathID(r)
	if !ok {
		h.fail(w, errNotFound)
		return
	}
	res, err := h.svc.Status(r.Context(), user, id)
	if err != nil {
		h.fail(w, err)
		return
	}
	u := res.Upload
	writeJSON(w, http.StatusOK, map[string]any{
		"upload_id": u.ID, "name": u.Name, "size": u.Size, "part_size": u.PartSize,
		"part_count": u.PartCount, "status": u.Status, "received_parts": res.ReceivedParts,
	})
}

func (h *Handler) complete(w http.ResponseWriter, r *http.Request, user uuid.UUID) {
	id, ok := pathID(r)
	if !ok {
		h.fail(w, errNotFound)
		return
	}
	node, err := h.svc.Complete(r.Context(), user, id)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, node)
}

func (h *Handler) abort(w http.ResponseWriter, r *http.Request, user uuid.UUID) {
	id, ok := pathID(r)
	if !ok {
		h.fail(w, errNotFound)
		return
	}
	if err := h.svc.Abort(r.Context(), user, id); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func pathID(r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	return id, err == nil
}

type errBody struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Existing *Node  `json:"existing,omitempty"`
}

// fail renders an *Error as JSON; anything else is an opaque 500.
func (h *Handler) fail(w http.ResponseWriter, err error) {
	var e *Error
	if errors.As(err, &e) {
		writeJSON(w, e.Status, errBody{Code: e.Code, Message: e.Message, Existing: e.Existing})
		return
	}
	h.log.Error("upload request failed", zap.Error(err))
	writeJSON(w, http.StatusInternalServerError, errBody{Code: "internal", Message: "internal error"})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
