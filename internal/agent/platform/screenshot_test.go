package platform

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

func solid(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestResizeAreaKeepsSolidColour(t *testing.T) {
	src := solid(1000, 563, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	dst := resizeArea(src, 333, 188)
	for y := range dst.Rect.Dy() {
		for x := range dst.Rect.Dx() {
			c := dst.RGBAAt(x, y)
			if c != (color.RGBA{R: 200, G: 100, B: 50, A: 255}) {
				t.Fatalf("pixel %d,%d = %v", x, y, c)
			}
		}
	}
}

func TestResizeAreaAveragesCheckerboard(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			v := uint8(0)
			if (x+y)%2 == 0 {
				v = 255
			}
			src.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}
	dst := resizeArea(src, 2, 2)
	for y := range 2 {
		for x := range 2 {
			c := dst.RGBAAt(x, y)
			if c.R < 126 || c.R > 129 {
				t.Fatalf("pixel %d,%d = %v, want mid grey", x, y, c)
			}
		}
	}
}

func TestResizeAreaFractionalScale(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 3, 1))
	src.SetRGBA(0, 0, color.RGBA{R: 0, A: 255})
	src.SetRGBA(1, 0, color.RGBA{R: 90, A: 255})
	src.SetRGBA(2, 0, color.RGBA{R: 180, A: 255})
	dst := resizeArea(src, 2, 1)
	// First output pixel covers source 0..1.5: (0*1 + 90*0.5) / 1.5 = 30.
	// Second covers 1.5..3: (90*0.5 + 180*1) / 1.5 = 150.
	if got := dst.RGBAAt(0, 0).R; got != 30 {
		t.Errorf("first pixel R = %d, want 30", got)
	}
	if got := dst.RGBAAt(1, 0).R; got != 150 {
		t.Errorf("second pixel R = %d, want 150", got)
	}
}

func TestEncodeScreenshotScalesDownOnly(t *testing.T) {
	big := solid(2000, 1000, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	data, w, h, err := encodeScreenshot(big, 1000, 80)
	if err != nil {
		t.Fatal(err)
	}
	if w != 1000 || h != 500 {
		t.Fatalf("size %dx%d, want 1000x500", w, h)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 1000 || cfg.Height != 500 {
		t.Fatalf("decoded config %+v err %v", cfg, err)
	}

	small := solid(300, 200, color.RGBA{A: 255})
	_, w, h, err = encodeScreenshot(small, 1000, 80)
	if err != nil || w != 300 || h != 200 {
		t.Fatalf("small image changed: %dx%d err %v", w, h, err)
	}

	_, w, h, err = encodeScreenshot(big, 0, 0)
	if err != nil || w != 2000 || h != 1000 {
		t.Fatalf("maxWidth 0 must keep the size: %dx%d err %v", w, h, err)
	}
}

func TestEncodeScreenshotConvertsOtherImageTypes(t *testing.T) {
	gray := image.NewGray(image.Rect(5, 5, 105, 55))
	_, w, h, err := encodeScreenshot(gray, 50, 70)
	if err != nil || w != 50 || h != 25 {
		t.Fatalf("got %dx%d err %v", w, h, err)
	}
}

func TestEncodeScreenshotRejectsEmpty(t *testing.T) {
	if _, _, _, err := encodeScreenshot(image.NewRGBA(image.Rect(0, 0, 0, 0)), 100, 70); err == nil {
		t.Fatal("empty image must fail")
	}
}
