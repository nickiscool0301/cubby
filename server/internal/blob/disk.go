package blob

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

const markerName = ".cubby-volume"

// Disk is a Store backed by a directory tree.
type Disk struct{ root string }

var _ Store = (*Disk)(nil)

// NewDisk prepares the layout under root. If the marker file is missing it
// creates nothing (so an unmounted drive isn't silently populated); callers
// should use CheckMarker before writing.
func NewDisk(root string) (*Disk, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	d := &Disk{root: root}
	if d.CheckMarker() != nil {
		return d, nil
	}
	for _, dir := range []string{"blobs", "thumbs", filepath.Join("tmp", "uploads")} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func (d *Disk) TempDir() string { return filepath.Join(d.root, "tmp", "uploads") }

func (d *Disk) CheckMarker() error {
	if _, err := os.Stat(filepath.Join(d.root, markerName)); err != nil {
		return ErrUnavailable
	}
	return nil
}

func (d *Disk) FreeBytes() (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(d.root, &st); err != nil {
		return 0, err
	}
	// Field widths differ between darwin and linux, hence the conversions.
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

// path turns a key into a filesystem path, rejecting anything that could
// escape root (absolute paths, "..", backslashes, NUL, non-canonical forms).
func (d *Disk) path(key string) (string, error) {
	if key == "" || strings.ContainsAny(key, "\x00\\") || path.IsAbs(key) || path.Clean(key) != key {
		return "", fmt.Errorf("blob: invalid key %q", key)
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == ".." || seg == "." || seg == "" {
			return "", fmt.Errorf("blob: invalid key %q", key)
		}
	}
	return filepath.Join(d.root, filepath.FromSlash(key)), nil
}

func (d *Disk) Put(ctx context.Context, key string, r io.Reader) (err error) {
	dst, err := d.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(d.TempDir(), 0o755); err != nil {
		return err
	}
	// Temp file lives under root/tmp so the final rename stays on one filesystem.
	f, err := os.CreateTemp(d.TempDir(), "put-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if _, err = io.Copy(f, &ctxReader{ctx, r}); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.Rename(f.Name(), dst)
}

func (d *Disk) Commit(ctx context.Context, tmpPath, key string) error {
	dst, err := d.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.Rename(tmpPath, dst)
}

func (d *Disk) Open(ctx context.Context, key string) (io.ReadSeekCloser, error) {
	p, err := d.path(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (d *Disk) Stat(ctx context.Context, key string) (Info, error) {
	p, err := d.path(key)
	if err != nil {
		return Info{}, err
	}
	st, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return Info{}, ErrNotFound
	}
	if err != nil {
		return Info{}, err
	}
	return Info{Size: st.Size(), ModTime: st.ModTime()}, nil
}

func (d *Disk) Delete(ctx context.Context, key string) error {
	p, err := d.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ctxReader makes io.Copy stop when the request context is cancelled.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
