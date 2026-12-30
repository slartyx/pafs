// Package cover picks the front cover among the images of a release folder and scales it down.
package cover

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"path/filepath"
	"slices"
	"strings"

	_ "image/gif" // registers the decoder
	_ "image/png" // registers the decoder

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // registers the decoder
	"golang.org/x/sync/semaphore"
)

// MaxSide is the longest side of a scaled cover in pixels.
const MaxSide = 600

// MaxSource is the largest image file that is read (bigger ones are scans, not covers).
const MaxSource = 40 << 20

// File is an image file in a release folder.
type File struct {
	Name string
	Size int64
	Root int // index of the library root the folder was found in
}

// IsImage reports whether name is an image file a browser shows after scaling.
func IsImage(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif":
		return !strings.HasPrefix(name, ".") // ._cover.jpg: macOS metadata, not an image
	}
	return false
}

// rank orders the images of a folder: lower is more likely the front cover; -1 = never.
// Words are compared without digits, so "cd1" counts as "cd" and "cover2" as "cover".
func rank(name string) int {
	n := strings.ToLower(strings.TrimSuffix(name, filepath.Ext(name)))
	words := map[string]bool{}
	for _, w := range strings.FieldsFunc(n, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') }) {
		words[strings.TrimRight(strings.TrimLeft(w, "0123456789"), "0123456789")] = true
	}
	has := func(ws ...string) bool {
		for _, w := range ws {
			if words[w] {
				return true
			}
		}
		return false
	}
	switch {
	case strings.Contains(n, "proof"): // photos of the physical release: never the cover
		return -1
	case has("front", "frontcover"):
		return 0
	case has("back", "backcover", "inlay", "inside", "tray", "rear", "booklet", "label", "cd", "disc", "disk", "vinyl", "obi", "spine"):
		return 3
	case has("cover", "covers") || strings.Contains(n, "cover") || strings.Contains(n, "front"):
		return 0
	case has("folder", "album", "albumart", "art", "artwork"):
		return 1
	}
	return 2
}

// Candidates returns the images of a release folder in the order they should be tried: names
// with cover/front first, then folder/album, then the rest, larger files first within each
// group. Proof photos and anything that is not an image are left out.
func Candidates(files []File) []File {
	var out []File
	for _, f := range files {
		if IsImage(f.Name) && rank(f.Name) >= 0 && f.Size > 0 && f.Size <= MaxSource {
			out = append(out, f)
		}
	}
	slices.SortStableFunc(out, func(a, b File) int {
		if c := cmp.Compare(rank(a.Name), rank(b.Name)); c != 0 {
			return c
		}
		if c := cmp.Compare(b.Size, a.Size); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// ThumbSide is the longest side of a thumbnail in the cover grid.
const ThumbSide = 256

// maxPixels is the largest image that is decoded, and all images decoded at the same time together:
// decoded, a pixel takes 4 bytes and more, however small the file is. A record sleeve scanned at
// 600 dpi has about 55 megapixels.
const maxPixels = 60_000_000

// ErrTooLarge: the image has more than maxPixels.
var ErrTooLarge = errors.New("image larger than 60 megapixels")

var decoding = semaphore.NewWeighted(maxPixels)

// decode decodes an image after a look at its dimensions. release has to be called when the image is
// no longer needed.
func decode(data []byte) (img image.Image, release func(), err error) {
	c, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, nil, err
	}
	if c.Width < 1 || c.Height < 1 {
		return nil, nil, image.ErrFormat
	}
	n := int64(c.Width) * int64(c.Height)
	if c.Width > maxPixels || c.Height > maxPixels || n > maxPixels {
		return nil, nil, ErrTooLarge
	}
	if err := decoding.Acquire(context.Background(), n); err != nil {
		return nil, nil, err
	}
	release = func() { decoding.Release(n) }
	defer func() {
		if v := recover(); v != nil { // a decoder tripped over a broken file: not a usable image
			img, err = nil, fmt.Errorf("image decoder: %v", v)
		}
		if err != nil {
			release()
			release = nil
		}
	}()
	img, _, err = image.Decode(bytes.NewReader(data))
	return img, release, err
}

// Scale decodes an image (JPEG, PNG, GIF, WebP) and returns it as a JPEG whose longest side is at
// most MaxSide pixels.
func Scale(data []byte) ([]byte, error) { return ScaleTo(data, MaxSide) }

// LogoTile decodes a logo and returns it as a square JPEG of MaxSide pixels: the logo centred on
// white with a margin, so it sits in the cover grid like a cover.
func LogoTile(data []byte) ([]byte, error) {
	src, release, err := decode(data)
	if err != nil {
		return nil, err
	}
	defer release()
	b := src.Bounds()
	if b.Dx() < 1 || b.Dy() < 1 {
		return nil, image.ErrFormat
	}
	inner := MaxSide * 8 / 10
	w, h := inner, inner
	if b.Dx() >= b.Dy() {
		h = max(1, b.Dy()*inner/b.Dx())
	} else {
		w = max(1, b.Dx()*inner/b.Dy())
	}
	dst := image.NewRGBA(image.Rect(0, 0, MaxSide, MaxSide))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	x, y := (MaxSide-w)/2, (MaxSide-h)/2
	draw.CatmullRom.Scale(dst, image.Rect(x, y, x+w, y+h), src, b, draw.Over, nil)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 88}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// ScaleTo is Scale for another size (never enlarges).
func ScaleTo(data []byte, side int) ([]byte, error) {
	src, release, err := decode(data)
	if err != nil {
		return nil, err
	}
	defer release()
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w > side || h > side {
		if w >= h {
			w, h = side, max(1, h*side/w)
		} else {
			w, h = max(1, w*side/h), side
		}
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src) // transparent PNGs on white
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
