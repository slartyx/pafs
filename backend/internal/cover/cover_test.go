package cover

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func names(fs []File) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Name)
	}
	return out
}

func TestCandidates(t *testing.T) {
	cases := []struct {
		files []File
		want  []string
	}{
		{ // cover/front first, proof never, back last
			[]File{{Name: "00-artist-title-back.jpg", Size: 900}, {Name: "00-artist-title-proof.jpg", Size: 5000},
				{Name: "00-artist-title-front.jpg", Size: 300}, {Name: "00-artist-title-cd1.jpg", Size: 800}},
			[]string{"00-artist-title-front.jpg", "00-artist-title-back.jpg", "00-artist-title-cd1.jpg"},
		},
		{ // a single image without a telling name is taken
			[]File{{Name: "00-some_artist-some_title.jpg", Size: 100}, {Name: "01-track.mp3", Size: 9999}, {Name: "x.nfo", Size: 1}},
			[]string{"00-some_artist-some_title.jpg"},
		},
		{ // "Cover.PNG" before folder.jpg, macOS metadata files and back covers named "back cover" handled
			[]File{{Name: "folder.jpg", Size: 900}, {Name: "._Cover.png", Size: 4}, {Name: "Cover.PNG", Size: 100}, {Name: "back cover.jpg", Size: 999}},
			[]string{"Cover.PNG", "folder.jpg", "back cover.jpg"},
		},
		{ // only proof photos: nothing
			[]File{{Name: "proof1.jpg", Size: 10}, {Name: "PROOF-2.jpg", Size: 10}},
			nil,
		},
		{ // several unnamed images: the largest first
			[]File{{Name: "a.jpg", Size: 10}, {Name: "b.jpg", Size: 30}, {Name: "c.webp", Size: 20}},
			[]string{"b.jpg", "c.webp", "a.jpg"},
		},
	}
	for i, c := range cases {
		if got := names(Candidates(c.files)); !equal(got, c.want) {
			t.Errorf("case %d: got %v, want %v", i, got, c.want)
		}
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestScale(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1200, 800))
	for y := 0; y < 800; y++ {
		for x := 0; x < 1200; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 90, 255})
		}
	}
	var src bytes.Buffer
	png.Encode(&src, img)
	out, err := Scale(src.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	got, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if b := got.Bounds(); b.Dx() != MaxSide || b.Dy() != 400 {
		t.Fatalf("scaled to %v, want 600x400", b)
	}
	if _, err := Scale([]byte("not an image")); err == nil {
		t.Fatal("garbage decoded without error")
	}
}
