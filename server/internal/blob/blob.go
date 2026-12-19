// Package blob stores file bytes on local disk, addressed by opaque keys.
package blob

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
)

var ErrNotFound = errors.New("blob: not found")
var ErrUnavailable = errors.New("blob: storage volume not mounted") // marker missing

type Info struct {
	Size    int64
	ModTime time.Time
}

// Store is the storage seam; Disk is the v1 implementation (S3 may follow).
type Store interface {
	Put(ctx context.Context, key string, r io.Reader) error // atomic (temp + rename)
	Commit(ctx context.Context, tmpPath, key string) error  // rename a finished temp file into place
	Open(ctx context.Context, key string) (io.ReadSeekCloser, error)
	Stat(ctx context.Context, key string) (Info, error)
	Delete(ctx context.Context, key string) error // missing = nil
	TempDir() string                              // <root>/tmp/uploads, same filesystem
	CheckMarker() error                           // ErrUnavailable if <root>/.cubby-volume missing
	FreeBytes() (uint64, error)
}

// NewKey returns "blobs/ab/cd/<uuidv7>". Sharding by the first 4 hex chars
// keeps directories small.
func NewKey() string {
	return shardedKey("blobs", uuid.Must(uuid.NewV7()).String(), "")
}

// ThumbKey maps "blobs/ab/cd/<uuid>" to "thumbs/ab/cd/<uuid>_256.jpg".
func ThumbKey(blobKey string) string {
	rest := strings.TrimPrefix(blobKey, "blobs/")
	return "thumbs/" + rest + "_256.jpg"
}

func shardedKey(prefix, id, suffix string) string {
	hex := strings.ReplaceAll(id, "-", "")
	return prefix + "/" + hex[0:2] + "/" + hex[2:4] + "/" + id + suffix
}
