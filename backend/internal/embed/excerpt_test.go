package embed

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestInHours(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 1, 1, h, 30, 0, 0, time.Local) }
	cases := []struct {
		spec string
		h    int
		want bool
	}{
		{"", 12, true}, {"1-7", 0, false}, {"1-7", 1, true}, {"1-7", 6, true}, {"1-7", 7, false},
		{"22-6", 23, true}, {"22-6", 3, true}, {"22-6", 12, false},
	}
	for _, c := range cases {
		if got, err := inHours(c.spec, at(c.h)); err != nil || got != c.want {
			t.Errorf("inHours(%q, %d:30) = %v, %v; want %v", c.spec, c.h, got, err, c.want)
		}
	}
	if _, err := inHours("evening", at(1)); err == nil {
		t.Error("bad spec accepted")
	}
}

func TestExcerptFLACHeader(t *testing.T) {
	// fLaC + STREAMINFO (not last) + a PICTURE block + "audio"
	f := []byte("fLaC")
	f = append(f, 0x00, 0, 0, 34)
	f = append(f, make([]byte, 34)...)
	f = append(f, 0x86, 0, 0x10, 0) // last block, type 6, 4096 bytes
	f = append(f, make([]byte, 4096)...)
	f = append(f, bytes.Repeat([]byte{0xff, 0xf8, 1, 2}, 200_000)...)
	p := filepath.Join(t.TempDir(), "x.flac")
	os.WriteFile(p, f, 0o644)

	b, err := readExcerpt(p, formatFLAC, int64(len(f)), 60_000, 0, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b[:4], []byte("fLaC")) || b[4] != 0x80 || b[7] != 34 {
		t.Fatalf("header: % x", b[:8])
	}
	want := int(float64(len(f))/60*10) + margin + 42
	if len(b) != want {
		t.Fatalf("excerpt %d bytes, want %d", len(b), want)
	}
	if _, err := readExcerpt(p, formatFLAC, int64(len(f)), 0, 0, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(p, []byte("ID3 not flac at all"), 0o644)
	if _, err := readExcerpt(p, formatFLAC, 19, 1000, 0, time.Second); err == nil {
		t.Fatal("non-FLAC accepted")
	}
}

// With PAFS_TEST_EMBEDDER (e.g. http://127.0.0.1:8091) and PAFS_TEST_AUDIO (a folder
// with test.mp3 and test.flac): the excerpts must decode and give a vector.
func TestExcerptDecodes(t *testing.T) {
	url, dir := os.Getenv("PAFS_TEST_EMBEDDER"), os.Getenv("PAFS_TEST_AUDIO")
	if url == "" || dir == "" {
		t.Skip("PAFS_TEST_EMBEDDER / PAFS_TEST_AUDIO not set")
	}
	c := NewClient(url)
	for _, name := range []string{"test.mp3", "test.flac"} {
		p := filepath.Join(dir, name)
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		format := int16(1)
		kbps := 320
		if filepath.Ext(name) == ".flac" {
			format, kbps = formatFLAC, 0
		}
		b, err := readExcerpt(p, format, st.Size(), 180_000, kbps, 30*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		r, err := c.Audio(context.Background(), b)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Logf("%s: %d KB excerpt -> %.1f s audio, %d windows, decode %d ms, model %d ms", name, len(b)>>10, r.Seconds, r.Windows, r.DecodeMs, r.InferMs)
		if r.Seconds < 25 || r.Windows != 3 {
			t.Fatalf("%s: only %.1f s decoded", name, r.Seconds)
		}
	}
	v1, err := c.Text(context.Background(), "a pure sine tone")
	if err != nil || len(v1) != Dim {
		t.Fatalf("text: %v", err)
	}
}
