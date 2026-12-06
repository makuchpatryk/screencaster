package explorer

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"testing"
)

func encode(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func decodeSize(t *testing.T, data []byte) image.Point {
	t.Helper()
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return image.Pt(cfg.Width, cfg.Height)
}

func TestThumbnail_viewportBecomesHalf(t *testing.T) { // decision 102
	src := image.NewNRGBA(image.Rect(0, 0, 1920, 1080))
	for i := 0; i < len(src.Pix); i += 4 {
		src.Pix[i+3] = 255
	}
	out, omitted, err := Thumbnail(encode(t, src))
	if err != nil || omitted {
		t.Fatalf("Thumbnail = %v, omitted %v", err, omitted)
	}
	if got := decodeSize(t, out); got != image.Pt(960, 540) {
		t.Errorf("size = %v, want 960x540", got)
	}
}

// A 2x2 checkerboard of black and white becomes one mid grey pixel.
func TestThumbnail_boxFilterAverages(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 2000, 2))
	for y := range 2 {
		for x := range 2000 {
			c := color.NRGBA{A: 255}
			if (x+y)%2 == 0 {
				c = color.NRGBA{255, 255, 255, 255}
			}
			src.SetNRGBA(x, y, c)
		}
	}
	out, _, err := Thumbnail(encode(t, src))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := img.At(10, 0).RGBA()
	for _, v := range []uint32{r >> 8, g >> 8, b >> 8} {
		if v < 125 || v > 130 {
			t.Fatalf("pixel = %d %d %d, want mid grey", r>>8, g>>8, b>>8)
		}
	}
}

func TestThumbnail_narrowPictureIsNotEnlarged(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 400, 300))
	out, omitted, err := Thumbnail(encode(t, src))
	if err != nil || omitted {
		t.Fatal(err, omitted)
	}
	if got := decodeSize(t, out); got != image.Pt(400, 300) {
		t.Errorf("size = %v, want 400x300 untouched", got)
	}
}

func TestThumbnail_badBytesAreAnError(t *testing.T) {
	if _, _, err := Thumbnail([]byte("not a png")); err == nil {
		t.Error("want an error")
	}
}

// Noise does not compress: a page of it is left out, not an error.
func TestThumbnail_overTheByteCapIsOmitted(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 1000, 450)) // noise at 960x432 is already over the cap
	rnd := rand.New(rand.NewSource(1))
	for i := 0; i < len(src.Pix); i += 4 {
		src.Pix[i], src.Pix[i+1], src.Pix[i+2], src.Pix[i+3] = uint8(rnd.Intn(256)), uint8(rnd.Intn(256)), uint8(rnd.Intn(256)), 255
	}
	out, omitted, err := Thumbnail(encode(t, src))
	if err != nil || !omitted || out != nil {
		t.Errorf("Thumbnail = %d bytes, omitted %v, %v; want omitted", len(out), omitted, err)
	}
}
