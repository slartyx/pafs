package transcode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

// Profile is one transcoding quality.
type Profile struct {
	Name        string // as in ?quality=
	Label       string // shown in the player, e.g. "opus 128k"
	Codec       string // ffmpeg encoder
	Bitrate     string
	Format      string // ffmpeg muxer
	ContentType string
}

// Profiles by name. "original" (the file as it is) is no profile: it needs no ffmpeg.
var Profiles = map[string]Profile{
	"opus192": {"opus192", "opus 192k", "libopus", "192k", "webm", "audio/webm; codecs=opus"},
	"opus128": {"opus128", "opus 128k", "libopus", "128k", "webm", "audio/webm; codecs=opus"},
	"opus64":  {"opus64", "opus 64k", "libopus", "64k", "webm", "audio/webm; codecs=opus"},
	"mp3192":  {"mp3192", "mp3 192k", "libmp3lame", "192k", "mp3", "audio/mpeg"},
}

// Args is the ffmpeg command line for file from start (seconds) in profile p, written to stdout.
// -ss before -i seeks with the file's own index (FLAC seek table, MP3 frames): only the part
// from start on is read from the share.
func Args(p Profile, file string, start float64) []string {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error"}
	if start > 0 {
		args = append(args, "-ss", strconv.FormatFloat(start, 'f', 3, 64))
	}
	// file: so that no part of a path is ever read as another ffmpeg protocol (pipe:, http:, concat:)
	args = append(args, "-i", "file:"+file, "-map", "0:a:0", "-vn", "-sn", "-dn", "-map_metadata", "-1", "-ac", "2",
		"-c:a", p.Codec, "-b:a", p.Bitrate)
	if p.Codec == "libopus" {
		args = append(args, "-vbr", "on", "-application", "audio", "-ar", "48000")
	} else {
		args = append(args, "-write_xing", "0") // a stream: the header could not be filled in afterwards
	}
	return append(args, "-f", p.Format, "pipe:1")
}

// Stream transcodes file into w until it ends or ctx is done (the client went away: ffmpeg is
// killed). It returns an error only when ffmpeg fails before writing anything.
func (f *FFmpeg) Stream(ctx context.Context, w io.Writer, p Profile, file string, start float64) error {
	cmd := exec.CommandContext(ctx, f.Path, Args(p, file, start)...)
	var stderr bytes.Buffer
	cmd.Stderr = &limitedBuffer{b: &stderr, max: 4096}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return nil // the client is gone already
		}
		return err
	}
	n, copyErr := io.Copy(w, out)
	waitErr := cmd.Wait()
	if n == 0 && ctx.Err() == nil && (waitErr != nil || copyErr != nil) {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = errors.Join(waitErr, copyErr).Error()
		}
		return fmt.Errorf("ffmpeg: %s", msg)
	}
	return nil
}

type limitedBuffer struct {
	b   *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.b.Len(); room > 0 {
		l.b.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}
