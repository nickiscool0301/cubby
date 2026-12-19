package thumb

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"

	"go.uber.org/zap"

	"cubby/internal/blob"
)

func newGen(t *testing.T) (*Generator, *blob.Disk) {
	t.Helper()
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, ".cubby-volume"), nil, 0o644)
	d, err := blob.NewDisk(root)
	if err != nil {
		t.Fatal(err)
	}
	return New(d, zap.NewNop()), d
}

func putImage(t *testing.T, d *blob.Disk, w, h int, enc func(io.Writer, image.Image) error) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := enc(&buf, img); err != nil {
		t.Fatal(err)
	}
	key := blob.NewKey()
	if err := d.Put(context.Background(), key, &buf); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestGenerateAndCache(t *testing.T) {
	g, d := newGen(t)
	ctx := context.Background()
	key := putImage(t, d, 1000, 500, png.Encode)

	rc, info, err := g.Open(ctx, key, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 256 || cfg.Height != 128 {
		t.Fatalf("got %dx%d", cfg.Width, cfg.Height)
	}
	if info.Size != int64(len(b)) {
		t.Fatalf("info size %d != %d", info.Size, len(b))
	}

	// Cache hit: delete the source; the cached thumbnail must still serve.
	d.Delete(ctx, key)
	rc, _, err = g.Open(ctx, key, "image/png")
	if err != nil {
		t.Fatalf("cache hit failed: %v", err)
	}
	rc.Close()
}

func TestPortraitAndSmall(t *testing.T) {
	g, d := newGen(t)
	ctx := context.Background()
	k1 := putImage(t, d, 300, 900, func(w io.Writer, i image.Image) error { return jpeg.Encode(w, i, nil) })
	rc, _, err := g.Open(ctx, k1, "image/jpeg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := jpeg.DecodeConfig(rc)
	rc.Close()
	if cfg.Width != 85 || cfg.Height != 256 {
		t.Fatalf("portrait %dx%d", cfg.Width, cfg.Height)
	}
	k2 := putImage(t, d, 40, 30, func(w io.Writer, i image.Image) error { return gif.Encode(w, i, nil) })
	rc, _, err = g.Open(ctx, k2, "image/gif")
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ = jpeg.DecodeConfig(rc)
	rc.Close()
	if cfg.Width != 40 || cfg.Height != 30 {
		t.Fatalf("small must not upscale: %dx%d", cfg.Width, cfg.Height)
	}
}

func TestUnsupported(t *testing.T) {
	g, _ := newGen(t)
	_, _, err := g.Open(context.Background(), "blobs/aa/bb/x", "application/pdf")
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("got %v", err)
	}
}

func TestMissingBlobAndCorrupt(t *testing.T) {
	g, d := newGen(t)
	ctx := context.Background()
	if _, _, err := g.Open(ctx, "blobs/aa/bb/missing", "image/png"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	key := blob.NewKey()
	d.Put(ctx, key, bytes.NewReader([]byte("not an image")))
	if _, _, err := g.Open(ctx, key, "image/png"); err == nil {
		t.Fatal("corrupt image should error")
	}
}

func TestHugeImageRejected(t *testing.T) {
	g, d := newGen(t)
	// Handcrafted PNG header claiming 20000x20000 (400 MP); no pixel data needed
	// because DecodeConfig only reads the header.
	var buf bytes.Buffer
	small := image.NewGray(image.Rect(0, 0, 1, 1))
	png.Encode(&buf, small)
	b := buf.Bytes()
	// IHDR width/height live at bytes 16..24.
	copy(b[16:20], []byte{0, 0, 0x4e, 0x20})
	copy(b[20:24], []byte{0, 0, 0x4e, 0x20})
	binary.BigEndian.PutUint32(b[29:33], crc32.ChecksumIEEE(b[12:29])) // fix IHDR CRC
	key := blob.NewKey()
	d.Put(context.Background(), key, bytes.NewReader(b))
	_, _, err := g.Open(context.Background(), key, "image/png")
	if err == nil || !bytes.Contains([]byte(err.Error()), []byte("too large")) {
		t.Fatalf("want too large, got %v", err)
	}
}

func TestConcurrent(t *testing.T) {
	g, d := newGen(t)
	key := putImage(t, d, 600, 600, png.Encode)
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() {
			rc, _, err := g.Open(context.Background(), key, "image/png")
			if err == nil {
				rc.Close()
			}
			errs <- err
		}()
	}
	for i := 0; i < 8; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}
