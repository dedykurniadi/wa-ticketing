package media

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func makeBigPNG(t *testing.T, w, h int, alpha uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8((x*73 ^ y*137) + x),
				G: uint8((y*97 ^ x*53) + y),
				B: uint8(((x + y) * 193) ^ (x * y)),
				A: alpha,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestEnsureThumbResizesAndCaches(t *testing.T) {
	d := Disk{Dir: t.TempDir()}

	// Buat PNG besar (> 48 KB dan > 480 px) tanpa transparansi -> harus di-resize & disimpan sebagai JPEG
	bigOpaque := makeBigPNG(t, 1200, 900, 255)
	if len(bigOpaque) <= thumbSkipBytes {
		t.Fatalf("ukuran uji kurang besar: %d", len(bigOpaque))
	}
	_, _, rel, err := d.Save(bytes.NewReader(bigOpaque), DefaultMaxBytes)
	if err != nil {
		t.Fatal(err)
	}

	outRel, outMime, err := d.EnsureThumb(rel, "image/png", 480)
	if err != nil {
		t.Fatal(err)
	}
	if outRel == rel || outMime != "image/jpeg" {
		t.Fatalf("harus menghasilkan thumbnail jpeg baru, dapat rel=%q mime=%q", outRel, outMime)
	}

	tf, err := d.Open(outRel)
	if err != nil {
		t.Fatal(err)
	}
	defer tf.Close()
	cfg, err := jpeg.DecodeConfig(tf)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 480 || cfg.Height != 360 {
		t.Errorf("dimensi thumbnail = %dx%d, want 480x360", cfg.Width, cfg.Height)
	}

	// Panggilan kedua memakai cache di disk (walau file asli dihapus, cache masih ketemu)
	if err := os.Remove(filepath.Join(d.Dir, rel)); err != nil {
		t.Fatal(err)
	}
	outRel2, outMime2, err := d.EnsureThumb(rel, "image/png", 480)
	if err != nil || outRel2 != outRel || outMime2 != "image/jpeg" {
		t.Errorf("cache tidak terpakai: rel=%q mime=%q err=%v", outRel2, outMime2, err)
	}
}

func TestEnsureThumbPreservesAlphaAsPNG(t *testing.T) {
	d := Disk{Dir: t.TempDir()}
	bigAlpha := makeBigPNG(t, 960, 1280, 180)
	if len(bigAlpha) <= thumbSkipBytes {
		t.Fatalf("ukuran uji kurang besar: %d", len(bigAlpha))
	}
	_, _, rel, err := d.Save(bytes.NewReader(bigAlpha), DefaultMaxBytes)
	if err != nil {
		t.Fatal(err)
	}

	outRel, outMime, err := d.EnsureThumb(rel, "image/png", 480)
	if err != nil {
		t.Fatal(err)
	}
	if outMime != "image/png" || outRel == rel {
		t.Fatalf("gambar transparan harus tetap PNG thumbnail: rel=%q mime=%q", outRel, outMime)
	}
	tf, err := d.Open(outRel)
	if err != nil {
		t.Fatal(err)
	}
	defer tf.Close()
	cfg, err := png.DecodeConfig(tf)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 360 || cfg.Height != 480 {
		t.Errorf("dimensi = %dx%d, want 360x480", cfg.Width, cfg.Height)
	}
}

func TestEnsureThumbSkipsSmallOrWebP(t *testing.T) {
	d := Disk{Dir: t.TempDir()}
	small := makeBigPNG(t, 100, 100, 255)
	_, _, rel, err := d.Save(bytes.NewReader(small), DefaultMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	outRel, outMime, err := d.EnsureThumb(rel, "image/png", 480)
	if err != nil || outRel != rel || outMime != "image/png" {
		t.Errorf("gambar kecil harus pakai asli: rel=%q mime=%q err=%v", outRel, outMime, err)
	}
	outRel, outMime, err = d.EnsureThumb(rel, "image/webp", 480)
	if err != nil || outRel != rel || outMime != "image/webp" {
		t.Errorf("webp harus pakai asli: rel=%q mime=%q err=%v", outRel, outMime, err)
	}
}
