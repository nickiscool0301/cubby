package blob

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func newTestDisk(t *testing.T) *Disk {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, markerName), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := NewDisk(root)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestPutOpenStatDelete(t *testing.T) {
	d := newTestDisk(t)
	ctx := context.Background()
	key := NewKey()
	if err := d.Put(ctx, key, strings.NewReader("hello")); err != nil {
		t.Fatal(err)
	}
	info, err := d.Stat(ctx, key)
	if err != nil || info.Size != 5 {
		t.Fatalf("stat: %v %+v", err, info)
	}
	f, err := d.Open(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	f.Close()
	if string(b) != "hello" {
		t.Fatalf("got %q", b)
	}
	if err := d.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err := d.Delete(ctx, key); err != nil {
		t.Fatalf("delete missing should be nil: %v", err)
	}
	if _, err := d.Open(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if _, err := d.Stat(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	// No temp leftovers.
	entries, _ := os.ReadDir(d.TempDir())
	if len(entries) != 0 {
		t.Fatalf("temp files left: %v", entries)
	}
}

func TestCommit(t *testing.T) {
	d := newTestDisk(t)
	tmp := filepath.Join(d.TempDir(), "up1")
	os.WriteFile(tmp, []byte("data"), 0o644)
	key := NewKey()
	if err := d.Commit(context.Background(), tmp, key); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatal("tmp should be gone")
	}
	if info, err := d.Stat(context.Background(), key); err != nil || info.Size != 4 {
		t.Fatalf("%v %+v", err, info)
	}
}

func TestPathTraversalRejected(t *testing.T) {
	d := newTestDisk(t)
	ctx := context.Background()
	for _, key := range []string{"", "../x", "blobs/../../x", "/etc/passwd", "blobs//x", "blobs/./x", "a\\b", "a\x00b", "blobs/x/"} {
		if err := d.Put(ctx, key, strings.NewReader("x")); err == nil {
			t.Errorf("Put(%q) should fail", key)
		}
		if _, err := d.Open(ctx, key); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("Open(%q) should be invalid-key error, got %v", key, err)
		}
		if err := d.Delete(ctx, key); err == nil {
			t.Errorf("Delete(%q) should fail", key)
		}
		if err := d.Commit(ctx, "x", key); err == nil {
			t.Errorf("Commit(%q) should fail", key)
		}
	}
}

func TestMarker(t *testing.T) {
	root := t.TempDir()
	d, err := NewDisk(root)
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(d.CheckMarker(), ErrUnavailable) {
		t.Fatal("want ErrUnavailable")
	}
	if _, err := os.Stat(filepath.Join(root, "blobs")); err == nil {
		t.Fatal("must not create dirs without marker")
	}
	os.WriteFile(filepath.Join(root, markerName), nil, 0o644)
	d2, _ := NewDisk(root)
	if d2.CheckMarker() != nil {
		t.Fatal("marker present")
	}
	if _, err := os.Stat(d2.TempDir()); err != nil {
		t.Fatal("temp dir should exist")
	}
}

func TestFreeBytes(t *testing.T) {
	d := newTestDisk(t)
	n, err := d.FreeBytes()
	if err != nil || n == 0 {
		t.Fatalf("%v %d", err, n)
	}
}

func TestKeys(t *testing.T) {
	k := NewKey()
	if !regexp.MustCompile(`^blobs/[0-9a-f]{2}/[0-9a-f]{2}/[0-9a-f-]{36}$`).MatchString(k) {
		t.Fatalf("bad key %s", k)
	}
	id := filepath.Base(k)
	if k != "blobs/"+id[0:2]+"/"+id[2:4]+"/"+id {
		t.Fatalf("shard mismatch %s", k)
	}
	if got, want := ThumbKey(k), "thumbs/"+k[len("blobs/"):]+"_256.jpg"; got != want {
		t.Fatalf("%s != %s", got, want)
	}
	if bytes.Equal([]byte(NewKey()), []byte(NewKey())) {
		t.Fatal("keys must be unique")
	}
}
