package upload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"cubby/internal/blob"
)

// Error is a failure with an HTTP meaning; the handler renders it as JSON.
type Error struct {
	Status   int
	Code     string
	Message  string
	Existing *Node // set for name_conflict
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func newErr(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Message: msg}
}

var errNotFound = newErr(http.StatusNotFound, "not_found", "not found")

type Service struct {
	repo  Repo
	store blob.Store
	cfg   Config
	log   *zap.Logger

	completing sync.Map // upload id -> struct{}; stops two concurrent completes of one upload
}

func NewService(repo Repo, store blob.Store, cfg Config, log *zap.Logger) *Service {
	return &Service{repo: repo, store: store, cfg: cfg, log: log}
}

func (s *Service) tempPath(id uuid.UUID) string { return filepath.Join(s.store.TempDir(), id.String()) }

type InitRequest struct {
	ParentID   uuid.UUID
	Name       string
	Size       int64
	OnConflict ConflictPolicy
}

type InitResult struct {
	UploadID  uuid.UUID
	PartSize  int
	PartCount int
}

func validName(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 255 &&
		!strings.ContainsAny(name, "/\x00")
}

func (s *Service) Init(ctx context.Context, userID uuid.UUID, req InitRequest) (InitResult, error) {
	if !validName(req.Name) {
		return InitResult{}, newErr(http.StatusBadRequest, "invalid_name", "name must be 1-255 bytes with no '/' or NUL")
	}
	if req.Size < 0 {
		return InitResult{}, newErr(http.StatusBadRequest, "invalid_size", "size must not be negative")
	}
	if req.Size > s.cfg.MaxFileSize {
		return InitResult{}, newErr(http.StatusRequestEntityTooLarge, "file_too_large", "file exceeds the maximum size")
	}
	switch req.OnConflict {
	case "":
		req.OnConflict = ConflictFail
	case ConflictFail, ConflictReplace, ConflictKeepBoth:
	default:
		return InitResult{}, newErr(http.StatusBadRequest, "invalid_on_conflict", "on_conflict must be fail, replace or keep_both")
	}

	if err := s.repo.CheckWritableFolder(ctx, userID, req.ParentID); err != nil {
		return InitResult{}, mapRepoErr(err)
	}
	if err := s.store.CheckMarker(); err != nil {
		return InitResult{}, newErr(http.StatusServiceUnavailable, "storage_unavailable", "storage volume is not available")
	}
	free, err := s.store.FreeBytes()
	if err != nil {
		return InitResult{}, err
	}
	// Written as two comparisons to avoid unsigned underflow.
	if free < uint64(req.Size) || free-uint64(req.Size) < s.cfg.MinFreeBytes {
		return InitResult{}, newErr(http.StatusInsufficientStorage, "insufficient_storage", "not enough free disk space")
	}
	if req.OnConflict == ConflictFail {
		if existing, err := s.repo.FindChild(ctx, req.ParentID, req.Name); err != nil {
			return InitResult{}, err
		} else if existing != nil {
			return InitResult{}, conflictErr(existing)
		}
	}

	now := time.Now()
	u := Upload{
		ID: uuid.Must(uuid.NewV7()), UserID: userID, ParentID: req.ParentID, Name: req.Name,
		Size: req.Size, PartSize: s.cfg.PartSize, PartCount: max(1, int((req.Size+int64(s.cfg.PartSize)-1)/int64(s.cfg.PartSize))),
		OnConflict: req.OnConflict, Status: StatusOpen, CreatedAt: now, UpdatedAt: now,
	}

	// Preallocate a sparse temp file; parts are written straight to their final offsets.
	f, err := os.OpenFile(s.tempPath(u.ID), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
	if err != nil {
		return InitResult{}, err
	}
	if err := f.Truncate(req.Size); err != nil {
		f.Close()
		os.Remove(f.Name())
		return InitResult{}, err
	}
	f.Close()
	if err := s.repo.CreateUpload(ctx, u); err != nil {
		os.Remove(s.tempPath(u.ID))
		return InitResult{}, err
	}
	return InitResult{UploadID: u.ID, PartSize: u.PartSize, PartCount: u.PartCount}, nil
}

// expectedLen is the exact byte length part n must have (the last may be short).
func expectedLen(u Upload, n int) int64 {
	off := int64(n) * int64(u.PartSize)
	return min(int64(u.PartSize), u.Size-off)
}

// PutPart streams one part to disk. contentLength is the declared length (-1 if unknown).
func (s *Service) PutPart(ctx context.Context, userID, id uuid.UUID, n int, contentLength int64, sumHex string, body io.Reader) error {
	u, err := s.repo.GetUpload(ctx, id, userID)
	if err != nil {
		return mapRepoErr(err)
	}
	if u.Status != StatusOpen {
		return newErr(http.StatusConflict, "upload_not_open", "upload is not open")
	}
	if n < 0 || n >= u.PartCount {
		return newErr(http.StatusBadRequest, "invalid_part", "part number out of range")
	}
	want, err := hex.DecodeString(sumHex)
	if err != nil || len(want) != sha256.Size {
		return newErr(http.StatusBadRequest, "invalid_checksum", "X-Part-SHA256 must be 64 hex characters")
	}
	size := expectedLen(u, n)
	if contentLength >= 0 && contentLength != size {
		return newErr(http.StatusBadRequest, "invalid_part_length", fmt.Sprintf("part %d must be %d bytes", n, size))
	}

	f, err := os.OpenFile(s.tempPath(id), os.O_WRONLY, 0)
	if errors.Is(err, os.ErrNotExist) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	defer f.Close()

	// Stream through a 32 KB buffer into the file and the hasher at once.
	// Reading size+1 bytes lets us notice a body that is too long.
	h := sha256.New()
	w := io.MultiWriter(io.NewOffsetWriter(f, int64(n)*int64(u.PartSize)), h)
	got, err := io.CopyBuffer(w, io.LimitReader(body, size+1), make([]byte, 32*1024))
	if err != nil {
		return err
	}
	if got != size {
		return newErr(http.StatusBadRequest, "invalid_part_length", fmt.Sprintf("part %d must be %d bytes", n, size))
	}
	sum := h.Sum(nil)
	if !slices.Equal(sum, want) {
		return newErr(http.StatusUnprocessableEntity, "checksum_mismatch", "part checksum does not match")
	}
	return s.repo.RecordPart(ctx, id, Part{Number: n, Size: int(size), SHA256: sum})
}

type StatusResult struct {
	Upload        Upload
	ReceivedParts []int
}

func (s *Service) Status(ctx context.Context, userID, id uuid.UUID) (StatusResult, error) {
	u, err := s.repo.GetUpload(ctx, id, userID)
	if err != nil {
		return StatusResult{}, mapRepoErr(err)
	}
	parts, err := s.repo.ListParts(ctx, id)
	if err != nil {
		return StatusResult{}, err
	}
	nums := make([]int, 0, len(parts))
	for _, p := range parts {
		nums = append(nums, p.Number)
	}
	slices.Sort(nums)
	return StatusResult{Upload: u, ReceivedParts: nums}, nil
}

func (s *Service) Complete(ctx context.Context, userID, id uuid.UUID) (Node, error) {
	u, err := s.repo.GetUpload(ctx, id, userID)
	if err != nil {
		return Node{}, mapRepoErr(err)
	}
	if u.Status != StatusOpen && u.Status != StatusCompleting { // completing: a retry after a crash
		return Node{}, newErr(http.StatusConflict, "upload_not_open", "upload is not open")
	}
	if _, busy := s.completing.LoadOrStore(id, struct{}{}); busy {
		return Node{}, newErr(http.StatusConflict, "upload_busy", "upload is already being completed")
	}
	defer s.completing.Delete(id)

	if err := s.repo.SetStatus(ctx, id, StatusCompleting); err != nil {
		return Node{}, err
	}
	if err := s.checkAllParts(ctx, u); err != nil {
		_ = s.repo.SetStatus(ctx, id, StatusOpen) // let the client send the missing parts
		return Node{}, err
	}

	tmp := s.tempPath(id)
	mimeType, sum, err := inspectFile(tmp, u)
	if errors.Is(err, os.ErrNotExist) {
		return Node{}, errNotFound
	}
	if err != nil {
		return Node{}, err
	}

	key := blob.NewKey()
	if err := s.store.Commit(ctx, tmp, key); err != nil {
		return Node{}, err
	}
	node, replaced, err := s.repo.Finalize(ctx, FinalizeParams{Upload: u, BlobKey: key, MimeType: mimeType, SHA256: sum})
	if err != nil {
		// The temp file is already renamed, so the upload can't resume: drop blob and upload.
		s.deleteBlob(key)
		if derr := s.repo.DeleteUpload(ctx, id); derr != nil {
			s.log.Warn("delete upload after failed finalize", zap.Error(derr))
		}
		if errors.Is(err, ErrNameConflict) {
			existing, _ := s.repo.FindChild(ctx, u.ParentID, u.Name)
			return Node{}, conflictErr(existing)
		}
		return Node{}, err
	}
	if replaced != "" {
		s.deleteBlob(replaced)
	}
	return node, nil
}

func (s *Service) checkAllParts(ctx context.Context, u Upload) error {
	parts, err := s.repo.ListParts(ctx, u.ID)
	if err != nil {
		return err
	}
	have := make(map[int]int, len(parts))
	for _, p := range parts {
		have[p.Number] = p.Size
	}
	var missing []int
	for n := 0; n < u.PartCount; n++ {
		if sz, ok := have[n]; !ok || int64(sz) != expectedLen(u, n) {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		return newErr(http.StatusConflict, "missing_parts", fmt.Sprintf("%d part(s) missing, first: %d", len(missing), missing[0]))
	}
	return nil
}

// inspectFile fsyncs the assembled file, sniffs its MIME type and hashes it.
func inspectFile(path string, u Upload) (string, []byte, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		return "", nil, err
	}
	if st, err := f.Stat(); err != nil {
		return "", nil, err
	} else if st.Size() != u.Size {
		return "", nil, fmt.Errorf("upload: temp file is %d bytes, want %d", st.Size(), u.Size)
	}
	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", nil, err
	}
	mimeType := sniffMime(head[:n], u.Name)

	h := sha256.New()
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", nil, err
	}
	if _, err := io.Copy(h, f); err != nil {
		return "", nil, err
	}
	return mimeType, h.Sum(nil), nil
}

// sniffMime trusts content sniffing, but falls back to the extension when
// sniffing is vague (e.g. .css or .json files sniff as text/plain).
func sniffMime(head []byte, name string) string {
	base := func(m string) string { m, _, _ = strings.Cut(m, ";"); return strings.TrimSpace(m) }
	m := base(http.DetectContentType(head))
	if m == "application/octet-stream" || m == "text/plain" {
		if byExt := base(mime.TypeByExtension(filepath.Ext(name))); byExt != "" {
			return byExt
		}
	}
	return m
}

func (s *Service) Abort(ctx context.Context, userID, id uuid.UUID) error {
	u, err := s.repo.GetUpload(ctx, id, userID)
	if err != nil {
		return mapRepoErr(err)
	}
	return s.abort(ctx, u)
}

func (s *Service) abort(ctx context.Context, u Upload) error {
	if err := os.Remove(s.tempPath(u.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.repo.DeleteUpload(ctx, u.ID)
}

// RunCleanup sweeps abandoned uploads hourly until ctx is done.
func (s *Service) RunCleanup(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		s.sweep(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Service) sweep(ctx context.Context) {
	old, err := s.repo.ListAbandoned(ctx, time.Now().Add(-s.cfg.AbandonAfter))
	if err != nil {
		s.log.Error("list abandoned uploads", zap.Error(err))
		return
	}
	for _, u := range old {
		if err := s.abort(ctx, u); err != nil {
			s.log.Error("abort abandoned upload", zap.String("id", u.ID.String()), zap.Error(err))
		}
	}
	if len(old) > 0 {
		s.log.Info("swept abandoned uploads", zap.Int("count", len(old)))
	}
}

// deleteBlob removes a blob and its cached thumbnail; failures only leak space.
func (s *Service) deleteBlob(key string) {
	for _, k := range []string{key, blob.ThumbKey(key)} {
		if err := s.store.Delete(context.Background(), k); err != nil {
			s.log.Warn("delete blob", zap.String("key", k), zap.Error(err))
		}
	}
}

func conflictErr(existing *Node) *Error {
	e := newErr(http.StatusConflict, "name_conflict", "a file with that name already exists")
	e.Existing = existing
	return e
}

func mapRepoErr(err error) error {
	if errors.Is(err, ErrNotFound) {
		return errNotFound
	}
	return err
}
