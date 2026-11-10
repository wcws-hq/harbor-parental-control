package platform

import (
	"bytes"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
)

const defaultJPEGQuality = 70

// encodeScreenshot scales img down to at most maxWidth pixels wide (never up)
// with an area-averaging filter and encodes it as JPEG. maxWidth <= 0 keeps
// the original size. It returns the encoded bytes and the final dimensions.
func encodeScreenshot(img image.Image, maxWidth, quality int) ([]byte, int, int, error) {
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return nil, 0, 0, errors.New("the captured screen image is empty")
	}
	src, ok := img.(*image.RGBA)
	if !ok || src.Rect.Min != (image.Point{}) {
		conv := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(conv, conv.Bounds(), img, b.Min, draw.Src)
		src = conv
	}
	out := src
	if maxWidth > 0 && src.Rect.Dx() > maxWidth {
		dh := (src.Rect.Dy()*maxWidth + src.Rect.Dx()/2) / src.Rect.Dx()
		if dh < 1 {
			dh = 1
		}
		out = resizeArea(src, maxWidth, dh)
	}
	if quality < 1 || quality > 100 {
		quality = defaultJPEGQuality
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: quality}); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), out.Rect.Dx(), out.Rect.Dy(), nil
}

// resizeArea shrinks src to dw x dh by averaging every source pixel that
// falls into a destination pixel, weighted by the covered fraction. It is a
// box filter, which is the right tool for large reductions of screen content:
// text stays legible and there is no aliasing. src must be opaque.
func resizeArea(src *image.RGBA, dw, dh int) *image.RGBA {
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	xScale := float64(sw) / float64(dw)
	yScale := float64(sh) / float64(dh)

	type span struct {
		first, last int
		w0, wN      float64 // weight of the first and last source pixel; the ones between have weight 1
	}
	spans := make([]span, dw)
	for dx := range dw {
		lo := float64(dx) * xScale
		hi := lo + xScale
		first := int(lo)
		last := int(hi)
		if float64(last) == hi {
			last--
		}
		if last >= sw {
			last = sw - 1
		}
		s := span{first: first, last: last, w0: 1, wN: 1}
		if first == last {
			s.w0 = hi - lo
		} else {
			s.w0 = float64(first+1) - lo
			s.wN = hi - float64(last)
		}
		spans[dx] = s
	}

	acc := make([]float32, dw*dh*3)
	row := make([]float32, dw*3)
	for sy := range sh {
		line := src.Pix[sy*src.Stride : sy*src.Stride+sw*4]
		for dx, s := range spans {
			var r, g, b float64
			for x := s.first; x <= s.last; x++ {
				w := 1.0
				if x == s.first {
					w = s.w0
				} else if x == s.last {
					w = s.wN
				}
				p := line[x*4:]
				r += float64(p[0]) * w
				g += float64(p[1]) * w
				b += float64(p[2]) * w
			}
			row[dx*3] = float32(r / xScale)
			row[dx*3+1] = float32(g / xScale)
			row[dx*3+2] = float32(b / xScale)
		}
		lo := float64(sy) / yScale
		hi := float64(sy+1) / yScale
		for dy := int(lo); dy < dh && float64(dy) < hi; dy++ {
			top := float64(dy)
			bot := top + 1
			if top < lo {
				top = lo
			}
			if bot > hi {
				bot = hi
			}
			w := float32(bot - top)
			if w <= 0 {
				continue
			}
			a := acc[dy*dw*3 : (dy+1)*dw*3]
			for i, v := range row {
				a[i] += v * w
			}
		}
	}

	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for dy := range dh {
		a := acc[dy*dw*3 : (dy+1)*dw*3]
		d := dst.Pix[dy*dst.Stride:]
		for dx := range dw {
			d[dx*4] = clamp8(a[dx*3])
			d[dx*4+1] = clamp8(a[dx*3+1])
			d[dx*4+2] = clamp8(a[dx*3+2])
			d[dx*4+3] = 255
		}
	}
	return dst
}

func clamp8(v float32) uint8 {
	v += 0.5
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v)
}
