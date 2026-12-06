package explorer

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"
)

const (
	// MaxShotWidth is the width explore_page's screenshot is cut down to: a
	// 1920x1080 viewport becomes 960x540, a quarter of the pixels, which is what
	// makes it cheap to read (decision 102).
	MaxShotWidth = 960
	// MaxShotBytes is the most a screenshot may weigh. A noisy page that
	// compresses worse is left out, with a flag, instead of failing the call.
	MaxShotBytes = 1 << 20
)

// Thumbnail cuts a PNG down to MaxShotWidth with a box filter (each new pixel
// is the mean of the source pixels it covers) and encodes it again. A picture
// that is already narrow is re-encoded as it is, never enlarged. omitted is
// true when the result is over MaxShotBytes. Pure: no browser, no I/O, and
// only the standard library (no new dependency, decision 102).
func Thumbnail(src []byte) (out []byte, omitted bool, err error) {
	img, err := png.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, false, err
	}
	b := img.Bounds()
	rgba := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)

	dst := rgba
	if w := rgba.Bounds().Dx(); w > MaxShotWidth {
		dst = boxDown(rgba, MaxShotWidth, max(rgba.Bounds().Dy()*MaxShotWidth/w, 1))
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, false, err
	}
	if buf.Len() > MaxShotBytes {
		return nil, true, nil
	}
	return buf.Bytes(), false, nil
}

// boxDown shrinks src to dw x dh: each destination pixel is the mean of the
// source rectangle [x*sw/dw, (x+1)*sw/dw) x [y*sh/dh, (y+1)*sh/dh).
func boxDown(src *image.NRGBA, dw, dh int) *image.NRGBA {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		y0, y1 := y*sh/dh, max((y+1)*sh/dh, y*sh/dh+1)
		for x := range dw {
			x0, x1 := x*sw/dw, max((x+1)*sw/dw, x*sw/dw+1)
			var r, g, b, a, n int
			for sy := y0; sy < y1; sy++ {
				row := src.Pix[sy*src.Stride:]
				for sx := x0; sx < x1; sx++ {
					p := row[sx*4 : sx*4+4]
					r, g, b, a, n = r+int(p[0]), g+int(p[1]), b+int(p[2]), a+int(p[3]), n+1
				}
			}
			o := dst.Pix[y*dst.Stride+x*4:]
			o[0], o[1], o[2], o[3] = uint8(r/n), uint8(g/n), uint8(b/n), uint8(a/n)
		}
	}
	return dst
}
