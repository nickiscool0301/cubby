package httpapi

import (
	"errors"
	"mime"
	"net/http"
	"strings"

	"go.uber.org/zap"

	"cubby/internal/auth"
	"cubby/internal/blob"
	"cubby/internal/thumb"
)

// mustDownload: uploaded files share our origin, so anything a browser could
// execute (HTML, SVG, XML) or that we can't classify is never rendered inline.
func mustDownload(mimeType string) bool {
	mt, _, err := mime.ParseMediaType(mimeType)
	if err != nil || mt == "" || mt == "application/octet-stream" {
		return true
	}
	switch mt {
	case "text/html", "image/svg+xml", "application/xhtml+xml", "text/xml", "application/xml":
		return true
	}
	return strings.HasSuffix(mt, "+xml")
}

func (s *server) content(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserID(r)
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	n, err := s.Nodes.Get(r.Context(), uid, id)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	if n.Kind != "file" || n.BlobKey == nil {
		writeError(w, http.StatusNotFound, "not_found", "not found")
		return
	}
	f, err := s.Store.Open(r.Context(), *n.BlobKey)
	if errors.Is(err, blob.ErrNotFound) {
		s.Log.Error("blob missing for node", zap.Stringer("node", n.ID), zap.String("key", *n.BlobKey))
		writeError(w, http.StatusNotFound, "not_found", "not found")
		return
	}
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	defer f.Close()

	mt := "application/octet-stream"
	if n.MimeType != nil && *n.MimeType != "" {
		mt = *n.MimeType
	}
	h := w.Header()
	h.Set("Content-Type", mt)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "private, no-cache")
	disp := "inline"
	if r.URL.Query().Get("download") == "1" || mustDownload(mt) {
		disp = "attachment"
	}
	h.Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": n.Name}))
	// ServeContent handles Range, If-Range, If-Modified-Since and 206 replies.
	http.ServeContent(w, r, n.Name, n.UpdatedAt, f)
}

func (s *server) thumbnail(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserID(r)
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	n, err := s.Nodes.Get(r.Context(), uid, id)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	if n.Kind != "file" || n.BlobKey == nil {
		writeError(w, http.StatusNotFound, "not_found", "not found")
		return
	}
	mt := ""
	if n.MimeType != nil {
		mt = *n.MimeType
	}
	f, info, err := s.Thumbs.Open(r.Context(), *n.BlobKey, mt)
	if errors.Is(err, thumb.ErrUnsupported) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_type", "no thumbnail for this file type")
		return
	}
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("X-Content-Type-Options", "nosniff")
	// The thumbnail is keyed by blob, and a replaced file gets a new blob, so it never goes stale.
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, "", info.ModTime, f)
}
