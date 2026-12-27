package transcode

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestArgs(t *testing.T) {
	a := Args(Profiles["opus128"], "/music/a b.flac", 73.5)
	s := strings.Join(a, " ")
	for _, want := range []string{"-ss 73.500 -i file:/music/a b.flac", "-c:a libopus -b:a 128k", "-f webm pipe:1", "-ar 48000"} {
		if !strings.Contains(s, want) {
			t.Errorf("args lack %q: %s", want, s)
		}
	}
	if slices.Index(a, "-ss") > slices.Index(a, "-i") {
		t.Error("-ss must come before -i (input seeking)")
	}
	if m := strings.Join(Args(Profiles["mp3192"], "x.mp3", 0), " "); strings.Contains(m, "-ss") || !strings.Contains(m, "-c:a libmp3lame -b:a 192k") || !strings.Contains(m, "-f mp3") {
		t.Errorf("mp3 args: %s", m)
	}
}

// tone writes a short test file with the local ffmpeg (skips the test without one).
func tone(t *testing.T, name string, seconds string) (*FFmpeg, string) {
	t.Helper()
	f := Detect("ffmpeg")
	if f == nil {
		t.Skip("no ffmpeg with libopus and libmp3lame")
	}
	p := filepath.Join(t.TempDir(), name)
	out, err := exec.Command(f.Path, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration="+seconds, p).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	return f, p
}

func TestStream(t *testing.T) {
	f, flac := tone(t, "t.flac", "6")
	var opus bytes.Buffer
	if err := f.Stream(context.Background(), &opus, Profiles["opus64"], flac, 0); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(opus.Bytes(), []byte{0x1a, 0x45, 0xdf, 0xa3}) || opus.Len() < 10000 {
		t.Fatalf("no webm: %d bytes % x", opus.Len(), opus.Bytes()[:min(8, opus.Len())])
	}
	var rest bytes.Buffer // from 4 s on: about a third of the full stream
	if err := f.Stream(context.Background(), &rest, Profiles["mp3192"], flac, 4); err != nil {
		t.Fatal(err)
	}
	var full bytes.Buffer
	f.Stream(context.Background(), &full, Profiles["mp3192"], flac, 0)
	if rest.Len() == 0 || rest.Len() > full.Len()/2 {
		t.Fatalf("seek: %d of %d bytes", rest.Len(), full.Len())
	}
	if err := f.Stream(context.Background(), &bytes.Buffer{}, Profiles["opus64"], filepath.Join(t.TempDir(), "missing.flac"), 0); err == nil {
		t.Fatal("missing file: no error")
	}
	// the client goes away: ffmpeg stops, no error
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.Stream(ctx, &bytes.Buffer{}, Profiles["opus64"], flac, 0); err != nil {
		t.Fatalf("cancelled: %v", err)
	}
}
