// Package upload implements the chunked, resumable upload protocol (DESIGN §7).
package upload

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

type ConflictPolicy string // "fail" | "replace" | "keep_both"

const (
	ConflictFail     ConflictPolicy = "fail"
	ConflictReplace  ConflictPolicy = "replace"
	ConflictKeepBoth ConflictPolicy = "keep_both"
)

type Status string // "open" | "completing" | "done" | "aborted"

const (
	StatusOpen       Status = "open"
	StatusCompleting Status = "completing"
	StatusDone       Status = "done"
	StatusAborted    Status = "aborted"
)

type Upload struct {
	ID, UserID, ParentID uuid.UUID
	Name                 string
	Size                 int64
	PartSize, PartCount  int
	OnConflict           ConflictPolicy
	Status               Status
	CreatedAt, UpdatedAt time.Time
}

type Part struct {
	Number int
	Size   int
	SHA256 []byte
}

// Node is what complete returns to the client (same JSON shape as backend-core's node).
type Node struct {
	ID        uuid.UUID  `json:"id"`
	SpaceID   uuid.UUID  `json:"space_id"`
	ParentID  *uuid.UUID `json:"parent_id"`
	Kind      string     `json:"kind"`
	Name      string     `json:"name"`
	Size      *int64     `json:"size,omitempty"`
	MimeType  *string    `json:"mime_type,omitempty"`
	CreatedBy uuid.UUID  `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

type FinalizeParams struct {
	Upload            Upload
	BlobKey, MimeType string
	SHA256            []byte
}

var ErrNotFound = errors.New("upload: not found")
var ErrNameConflict = errors.New("upload: name conflict")

// Repo is implemented by backend-core on top of Postgres.
type Repo interface {
	// ErrNotFound if parent doesn't exist, isn't a folder, or user isn't a member of its space.
	CheckWritableFolder(ctx context.Context, userID, folderID uuid.UUID) error
	// Existing child with that name, or (nil, nil).
	FindChild(ctx context.Context, parentID uuid.UUID, name string) (*Node, error)
	CreateUpload(ctx context.Context, u Upload) error
	GetUpload(ctx context.Context, id, userID uuid.UUID) (Upload, error) // ErrNotFound if not the user's
	SetStatus(ctx context.Context, id uuid.UUID, s Status) error         // also bumps updated_at
	RecordPart(ctx context.Context, uploadID uuid.UUID, p Part) error    // upsert, bumps upload.updated_at
	ListParts(ctx context.Context, uploadID uuid.UUID) ([]Part, error)
	DeleteUpload(ctx context.Context, id uuid.UUID) error
	ListAbandoned(ctx context.Context, olderThan time.Time) ([]Upload, error) // status open/completing
	// One transaction: apply OnConflict (fail → ErrNameConflict, keep_both → "name (n).ext",
	// replace → repoint existing file node to new blob), insert/update node, mark upload done.
	// Returns the node and the replaced blob key ("" if none) which the caller deletes after commit.
	Finalize(ctx context.Context, p FinalizeParams) (Node, string, error)
}

type Config struct {
	PartSize     int
	MaxFileSize  int64
	MinFreeBytes uint64
	AbandonAfter time.Duration
}
