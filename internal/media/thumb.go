package media

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	stdmime "mime"
	"os"
	"path/filepath"
	"strings"
)

const (
	DefaultThumbDim  = 480
	thumbSkipBytes   = 48 << 10   // berkas <= 48 KB tidak perlu di-resize
	maxDecodePixels  = 40_000_000 // lindungi memori dari decompression bomb
	thumbJPEGQuality = 82
)

// EnsureThumb menyiapkan versi thumbnail untuk gambar besar dan menyimpannya di
// <Dir>/thumb/<rel>.jpg|.png. Untuk gambar kecil atau format non-thumb (mis. webp),
// mengembalikan rel dan srcMime asli.
func (d Disk) EnsureThumb(rel, srcMime string, maxDim int) (outRel, outMime string, err error) {
	if !d.Enabled() {
		return "", "", errors.New("MEDIA_DIR belum diatur")
	}
	if rel == "" || !filepath.IsLocal(rel) {
		return "", "", errors.New("path media tidak valid")
	}
	if mt, _, err := stdmime.ParseMediaType(srcMime); err == nil {
		srcMime = mt
	} else {
		srcMime = strings.ToLower(strings.TrimSpace(srcMime))
	}
	switch srcMime {
	case "image/jpeg", "image/png", "image/gif":
	default:
		return rel, srcMime, nil
	}
	if maxDim <= 0 {
		maxDim = DefaultThumbDim
	}

	jpgRel := filepath.Join("thumb", rel+".jpg")
	if _, err := os.Stat(filepath.Join(d.Dir, jpgRel)); err == nil {
		return jpgRel, "image/jpeg", nil
	}
	pngRel := filepath.Join("thumb", rel+".png")
	if _, err := os.Stat(filepath.Join(d.Dir, pngRel)); err == nil {
		return pngRel, "image/png", nil
	}

	f, err := d.Open(rel)
	if err != nil {
		return "", "", err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return "", "", err
	}
	if st.Size() <= thumbSkipBytes {
		return rel, srcMime, nil
	}

	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return "", "", fmt.Errorf("baca dimensi gambar: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return "", "", errors.New("dimensi gambar tidak valid")
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxDecodePixels {
		return "", "", errors.New("resolusi gambar terlalu besar untuk thumbnail")
	}
	if cfg.Width <= maxDim && cfg.Height <= maxDim && st.Size() <= 150<<10 {
		return rel, srcMime, nil
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", "", err
	}
	src, _, err := image.Decode(f)
	if err != nil {
		return "", "", fmt.Errorf("decode gambar: %w", err)
	}

	w, h := fitDimensions(cfg.Width, cfg.Height, maxDim)
	dst, hasAlpha := resizeArea(src, w, h)

	outRel, outMime = jpgRel, "image/jpeg"
	if hasAlpha {
		outRel, outMime = pngRel, "image/png"
	}

	if err := d.writeThumbFile(outRel, dst, hasAlpha); err != nil {
		return "", "", err
	}
	return outRel, outMime, nil
}

func fitDimensions(w, h, maxDim int) (int, int) {
	if w <= maxDim && h <= maxDim {
		return w, h
	}
	if w >= h {
		nh := h * maxDim / w
		if nh < 1 {
			nh = 1
		}
		return maxDim, nh
	}
	nw := w * maxDim / h
	if nw < 1 {
		nw = 1
	}
	return nw, maxDim
}

func resizeArea(src image.Image, dstW, dstH int) (*image.NRGBA, bool) {
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	hasAlpha := false

	for dy := 0; dy < dstH; dy++ {
		sy0 := b.Min.Y + dy*srcH/dstH
		sy1 := b.Min.Y + (dy+1)*srcH/dstH
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		stepY := (sy1 - sy0) / 4
		if stepY < 1 {
			stepY = 1
		}
		for dx := 0; dx < dstW; dx++ {
			sx0 := b.Min.X + dx*srcW/dstW
			sx1 := b.Min.X + (dx+1)*srcW/dstW
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			stepX := (sx1 - sx0) / 4
			if stepX < 1 {
				stepX = 1
			}

			var sr, sg, sb, sa, count uint64
			for y := sy0; y < sy1; y += stepY {
				for x := sx0; x < sx1; x += stepX {
					c := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
					sr += uint64(c.R)
					sg += uint64(c.G)
					sb += uint64(c.B)
					sa += uint64(c.A)
					count++
				}
			}
			a := uint8(sa / count)
			if a < 255 {
				hasAlpha = true
			}
			dst.SetNRGBA(dx, dy, color.NRGBA{
				R: uint8(sr / count),
				G: uint8(sg / count),
				B: uint8(sb / count),
				A: a,
			})
		}
	}
	return dst, hasAlpha
}

func (d Disk) writeThumbFile(rel string, img image.Image, asPNG bool) error {
	tmpDir := filepath.Join(d.Dir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(tmpDir, "th-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if asPNG {
		err = png.Encode(tmp, img)
	} else {
		err = jpeg.Encode(tmp, img, &jpeg.Options{Quality: thumbJPEGQuality})
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}

	dstPath := filepath.Join(d.Dir, rel)
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o750); err != nil {
		return err
	}
	return os.Rename(tmpPath, dstPath)
}
