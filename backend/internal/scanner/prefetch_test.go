package scanner

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalCopyKeepsTagRegions(t *testing.T) {
	dir := t.TempDir()
	// ID3v2 tag of 300 KB (syncsafe size), 2 MB of "audio", ID3v1 at the end
	tagLen := 300 << 10
	head := []byte{'I', 'D', '3', 3, 0, 0, byte(tagLen >> 21 & 0x7f), byte(tagLen >> 14 & 0x7f), byte(tagLen >> 7 & 0x7f), byte(tagLen & 0x7f)}
	body := make([]byte, tagLen+2<<20)
	rand.Read(body)
	data := append(head, body...)
	copy(data[len(data)-128:], []byte("TAG"))
	src := filepath.Join(dir, "a.mp3")
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}

	p, cleanup, ok := localCopy(src, int64(len(data)))
	if !ok {
		t.Fatal("localCopy failed")
	}
	defer cleanup()
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(data) {
		t.Fatalf("size %d, want %d", len(got), len(data))
	}
	wantHead := 10 + tagLen + headMin
	if !bytes.Equal(got[:wantHead], data[:wantHead]) {
		t.Error("tag and first frames differ")
	}
	if bytes.Equal(got[len(got)-128:], data[len(data)-128:]) {
		t.Error("tail was read although the file has an ID3v2 tag (costs a seek on the NAS)")
	}
	if bytes.Equal(got[wantHead:wantHead+4096], data[wantHead:wantHead+4096]) {
		t.Error("audio in the middle was copied (should stay a hole)")
	}
	if filepath.Ext(p) != ".mp3" {
		t.Errorf("extension lost: %s", p)
	}
}

func TestLocalCopyID3v1Only(t *testing.T) {
	dir := t.TempDir()
	data := make([]byte, 3<<20)
	rand.Read(data)
	data[0], data[1] = 0xff, 0xfb // MPEG frame sync, no ID3v2
	copy(data[len(data)-128:], []byte("TAGtitle"))
	src := filepath.Join(dir, "c.mp3")
	os.WriteFile(src, data, 0o644)
	p, cleanup, ok := localCopy(src, int64(len(data)))
	if !ok {
		t.Fatal("localCopy failed")
	}
	defer cleanup()
	got, _ := os.ReadFile(p)
	if !bytes.Equal(got[:headMin], data[:headMin]) || !bytes.Equal(got[len(got)-tailBytes:], data[len(data)-tailBytes:]) {
		t.Error("head or ID3v1 tail differs")
	}
}

func TestLocalCopySmallFile(t *testing.T) {
	dir := t.TempDir()
	data := make([]byte, 50<<10)
	rand.Read(data)
	src := filepath.Join(dir, "b.flac")
	copy(data, "fLaC")
	data[4] = 0x80 // last metadata block, length 0
	data[5], data[6], data[7] = 0, 0, 0
	os.WriteFile(src, data, 0o644)
	p, cleanup, ok := localCopy(src, int64(len(data)))
	if !ok {
		t.Fatal("localCopy failed")
	}
	defer cleanup()
	got, _ := os.ReadFile(p)
	if !bytes.Equal(got, data) {
		t.Error("small file must be copied completely")
	}
}
