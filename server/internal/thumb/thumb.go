// Package thumb lazily generates and caches 256px JPEG thumbnails.
package thumb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif" // register decoders
	"image/jpeg"
	_ "image/png"
	"io"
	"strings"

	"go.uber.org/zap"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"golang.org/x/sync/singleflight"

	"cubby/internal/blob"
)

var ErrUnsupported = errors.New("thumb: unsupported type")

const (
	maxDim    = 256
	jpegQual  = 80
	maxPixels = 100_000_000 // refuse to decode anything bigger (memory bomb guard)
)

var supported = map[string]bool{
	"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true,
}

type Generator struct {
	store blob.Store
	log   *zap.Logger
	group singleflight.Group
}

func New(store blob.Store, log *zap.Logger) *Generator {
	return &Generator{store: store, log: log}
}

// Open returns the cached thumbnail for blobKey, generating it on first use.
func (g *Generator) Open(ctx context.Context, blobKey, mime string) (io.ReadSeekCloser, blob.Info, error) {
	mime, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(mime)), ";")
	if !supported[strings.TrimSpace(mime)] {
		return nil, blob.Info{}, ErrUnsupported
	}
	tkey := blob.ThumbKey(blobKey)

	if info, err := g.store.Stat(ctx, tkey); err == nil {
		return g.openThumb(ctx, tkey, info)
	} else if !errors.Is(err, blob.ErrNotFound) {
		return nil, blob.Info{}, err
	}

	// Concurrent requests for the same thumbnail share one generation. The
	// work ignores the first caller's cancellation so others aren't failed by it.
	_, err, _ := g.group.Do(tkey, func() (any, error) {
		return nil, g.generate(context.WithoutCancel(ctx), blobKey, tkey)
	})
	if err != nil {
		return nil, blob.Info{}, err
	}
	info, err := g.store.Stat(ctx, tkey)
	if err != nil {
		return nil, blob.Info{}, err
	}
	return g.openThumb(ctx, tkey, info)
}

func (g *Generator) openThumb(ctx context.Context, tkey string, info blob.Info) (io.ReadSeekCloser, blob.Info, error) {
	rc, err := g.store.Open(ctx, tkey)
	if err != nil {
		return nil, blob.Info{}, err
	}
	return rc, info, nil
}

func (g *Generator) generate(ctx context.Context, blobKey, tkey string) error {
	src, err := g.store.Open(ctx, blobKey)
	if err != nil {
		return err
	}
	defer src.Close()

	// DecodeConfig reads only the header, so we can reject huge images
	// before allocating their pixels.
	cfg, _, err := image.DecodeConfig(src)
	if err != nil {
		return fmt.Errorf("thumb: read image header: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return fmt.Errorf("thumb: image too large (%dx%d)", cfg.Width, cfg.Height)
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return err
	}
	img, _, err := image.Decode(src)
	if err != nil {
		return fmt.Errorf("thumb: decode: %w", err)
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, resize(img), &jpeg.Options{Quality: jpegQual}); err != nil {
		return err
	}
	g.log.Debug("thumbnail generated", zap.String("key", tkey), zap.Int("bytes", buf.Len()))
	return g.store.Put(ctx, tkey, &buf)
}

// resize fits img within maxDim x maxDim keeping aspect ratio (never upscales)
// and flattens transparency onto white, since JPEG has no alpha.
func resize(img image.Image) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w > maxDim || h > maxDim {
		if w >= h {
			h = max(1, h*maxDim/w)
			w = maxDim
		} else {
			w = max(1, w*maxDim/h)
			h = maxDim
		}
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	if w == b.Dx() && h == b.Dy() {
		draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Over)
	} else {
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Over, nil)
	}
	return dst
}
