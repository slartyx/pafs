package cover

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"testing"
)

// claims returns a small PNG whose header names other dimensions.
func claims(t *testing.T, w, h uint32) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	p := b.Bytes()
	binary.BigEndian.PutUint32(p[16:], w)
	binary.BigEndian.PutUint32(p[20:], h)
	binary.BigEndian.PutUint32(p[29:], crc32.ChecksumIEEE(p[12:29]))
	return p
}

func TestImageTooLarge(t *testing.T) {
	image.RegisterFormat("broken", "BROKEN", func(io.Reader) (image.Image, error) { panic("index out of range") },
		func(io.Reader) (image.Config, error) {
			return image.Config{ColorModel: color.GrayModel, Width: 100, Height: 100}, nil
		})
	for name, f := range map[string]func([]byte) ([]byte, error){"Scale": Scale, "LogoTile": LogoTile} {
		for _, d := range [][2]uint32{{12000, 12000}, {60_000_001, 1}, {1 << 20, 1 << 20}} {
			if _, err := f(claims(t, d[0], d[1])); !errors.Is(err, ErrTooLarge) {
				t.Errorf("%s %v: %v", name, d, err)
			}
		}
		if _, err := f([]byte("BROKEN")); err == nil {
			t.Errorf("%s: panic of the decoder not reported", name)
		}
		var ok bytes.Buffer
		png.Encode(&ok, image.NewGray(image.Rect(0, 0, 900, 900)))
		if _, err := f(ok.Bytes()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if !decoding.TryAcquire(maxPixels) {
		t.Fatal("budget for images not given back")
	}
	decoding.Release(maxPixels)
}
