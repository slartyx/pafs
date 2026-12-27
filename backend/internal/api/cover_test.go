package api_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func pngOf(w, h int, c color.Color) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

// mp3WithPicture is an ID3v2.3 tag with an APIC frame followed by a few silent MPEG frames.
func mp3WithPicture(pic []byte) []byte {
	var frame bytes.Buffer
	frame.WriteByte(0) // text encoding
	frame.WriteString("image/png\x00")
	frame.WriteByte(3) // front cover
	frame.WriteByte(0) // empty description
	frame.Write(pic)
	var tag bytes.Buffer
	tag.WriteString("APIC")
	binary.Write(&tag, binary.BigEndian, uint32(frame.Len()))
	tag.Write([]byte{0, 0})
	tag.Write(frame.Bytes())
	n := tag.Len()
	var out bytes.Buffer
	out.WriteString("ID3\x03\x00\x00")
	out.Write([]byte{byte(n >> 21 & 0x7f), byte(n >> 14 & 0x7f), byte(n >> 7 & 0x7f), byte(n & 0x7f)})
	out.Write(tag.Bytes())
	for i := 0; i < 20; i++ { // MPEG-1 layer III, 128 kbit/s, 44.1 kHz: 417-byte frames
		out.Write([]byte{0xff, 0xfb, 0x90, 0x00})
		out.Write(make([]byte, 413))
	}
	return out.Bytes()
}

func TestCovers(t *testing.T) {
	e := setup(t)
	e.cfg.CacheDir = t.TempDir()
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	ctx := context.Background()
	folderID := func(name string) int64 {
		var id int64
		if err := e.pool.QueryRow(ctx, `SELECT id FROM folders WHERE name = $1`, name).Scan(&id); err != nil {
			t.Fatalf("folder %s: %v", name, err)
		}
		return id
	}
	coverOf := func(id int64) *string {
		var c *string
		e.pool.QueryRow(ctx, `SELECT cover FROM folders WHERE id = $1`, id).Scan(&c)
		return c
	}
	get := func(id int64, hdr map[string]string) (int, []byte, string) {
		resp := e.do("GET", fmt.Sprintf("/api/folders/%d/cover", id), nil, hdr)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b, resp.Header.Get("ETag")
	}

	// images in the folder: front wins over back, proof photos never
	rel := folderID("Some_Artist-Some_Title-(LA001)-WEB-2024-GRP")
	dir := filepath.Join(e.root, "labels", "Label_A_(LA)", "Some_Artist-Some_Title-(LA001)-WEB-2024-GRP")
	write(t, filepath.Join(dir, "00-some_artist-some_title-proof.png"), pngOf(2000, 2000, color.White))
	write(t, filepath.Join(dir, "00-some_artist-some_title-back.png"), pngOf(900, 900, color.Black))
	write(t, filepath.Join(dir, "00-some_artist-some_title-front.png"), pngOf(1200, 1000, color.RGBA{200, 0, 0, 255}))
	status, body, etag := get(rel, nil)
	if status != 200 {
		t.Fatalf("cover: status %d: %s", status, body)
	}
	img, err := jpeg.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("cover is no JPEG: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 600 || b.Dy() != 500 {
		t.Fatalf("cover size %v, want 600x500", b)
	}
	if r, _, _, _ := img.At(300, 250).RGBA(); r>>8 < 150 {
		t.Fatalf("not the red front cover")
	}
	if c := coverOf(rel); c == nil || *c != "file:0/00-some_artist-some_title-front.png" {
		t.Fatalf("remembered cover %v", c)
	}
	// from the cache now: the share is not read again, and the ETag answers 304
	os.Remove(filepath.Join(dir, "00-some_artist-some_title-front.png"))
	if status, _, _ := get(rel, nil); status != 200 {
		t.Fatalf("cached cover: status %d", status)
	}
	if status, _, _ := get(rel, map[string]string{"If-None-Match": etag}); status != 304 {
		t.Fatalf("If-None-Match: status %d, want 304", status)
	}
	// the grid's thumbnail too: made once, then from the cache, 304 with its own ETag
	thumb := func(hdr map[string]string) (int, []byte, string) {
		resp := e.do("GET", fmt.Sprintf("/api/folders/%d/cover?s=thumb", rel), nil, hdr)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b, resp.Header.Get("ETag")
	}
	status, body, ttag := thumb(nil)
	if m, err := jpeg.Decode(bytes.NewReader(body)); status != 200 || err != nil || m.Bounds().Dx() != 256 || ttag == etag {
		t.Fatalf("thumbnail: %d %v, etag %s (cover %s)", status, err, ttag, etag)
	}
	if status, body2, ttag2 := thumb(nil); status != 200 || !bytes.Equal(body2, body) || ttag2 != ttag {
		t.Fatalf("cached thumbnail: %d, etag %s", status, ttag2)
	}
	if status, _, _ := thumb(map[string]string{"If-None-Match": ttag}); status != 304 {
		t.Fatalf("thumbnail If-None-Match: status %d, want 304", status)
	}
	if status, _, _ := thumb(map[string]string{"If-None-Match": etag}); status != 200 {
		t.Fatalf("thumbnail with the cover's ETag: status %d, want 200", status)
	}

	// no image in the folder: the picture embedded in the first track
	emb := folderID("Other-Album-WEB-2024-XYZ")
	// the fixture track is random bytes named .flac: put a tagged MP3 in its place
	embDir := filepath.Join(e.root, "mp3", "2024", "2024-10", "Other-Album-WEB-2024-XYZ")
	os.Remove(filepath.Join(embDir, "01-other-one.flac"))
	write(t, filepath.Join(embDir, "01-other-one.mp3"), mp3WithPicture(pngOf(300, 300, color.RGBA{0, 0, 200, 255})))
	e.pool.Exec(ctx, `UPDATE tracks SET filename = '01-other-one.mp3' WHERE folder_id = $1`, emb)
	if status, body, _ := get(emb, nil); status != 200 {
		t.Fatalf("embedded cover: status %d: %s", status, body)
	}
	if c := coverOf(emb); c == nil || len(*c) < 5 || (*c)[:4] != "tag:" {
		t.Fatalf("remembered embedded cover %v", c)
	}

	// neither: 404, remembered as none
	none := folderID("Some_DJ-Fabric_101-(FABRIC101)-WEB-2018-GRP")
	if status, _, _ := get(none, nil); status != 404 {
		t.Fatalf("release without cover: status %d", status)
	}
	if c := coverOf(none); c == nil || *c != "" {
		t.Fatalf("release without cover remembered as %v, want empty", c)
	}
	// a label folder is no release
	if status, _, _ := get(folderID("Label_A_(LA)"), nil); status != 404 {
		t.Fatalf("label folder: status %d", status)
	}

	// a scan that sees the folder change forgets the choice
	e.pool.Exec(ctx, `UPDATE folders SET dir_mtime = dir_mtime - interval '1 day' WHERE id = $1`, rel)
	if err := e.sc.Run(ctx, "quick"); err != nil {
		t.Fatal(err)
	}
	if c := coverOf(rel); c != nil {
		t.Fatalf("cover after the folder changed: %v, want NULL", *c)
	}
}
