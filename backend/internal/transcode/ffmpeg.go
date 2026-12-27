// Package transcode turns audio files into smaller streams with ffmpeg while they are played:
// Opus in WebM or MP3, from any position (seeking starts a new ffmpeg at that second).
package transcode

import (
	"bytes"
	"context"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// FFmpeg is a usable ffmpeg binary.
type FFmpeg struct {
	Path    string
	Version string // e.g. "ffmpeg 6.1.1"
}

// Detect runs "<path> -version" once. nil = no usable ffmpeg (transcoding off). The binary must
// have the encoders pafs uses (libopus, libmp3lame).
func Detect(path string) *FFmpeg {
	if path == "" {
		path = "ffmpeg"
	}
	abs, err := exec.LookPath(path)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, abs, "-hide_banner", "-version").Output()
	if err != nil {
		return nil
	}
	enc, err := exec.CommandContext(ctx, abs, "-hide_banner", "-encoders").Output()
	if err != nil || !bytes.Contains(enc, []byte("libopus")) || !bytes.Contains(enc, []byte("libmp3lame")) {
		return nil
	}
	return &FFmpeg{Path: abs, Version: parseVersion(string(out))}
}

var (
	releaseRe = regexp.MustCompile(`^\d+\.\d+`)
	gitRe     = regexp.MustCompile(`^.*?-git-[0-9a-f]+`)
)

// parseVersion: "ffmpeg version 6.1.1-3ubuntu5 Copyright ..." -> "ffmpeg 6.1.1".
func parseVersion(out string) string {
	line, _, _ := strings.Cut(out, "\n")
	f := strings.Fields(line)
	if len(f) < 3 || f[1] != "version" {
		return "ffmpeg"
	}
	v := strings.TrimPrefix(f[2], "n")
	if releaseRe.MatchString(v) {
		// a release: 6.1.1-3ubuntu5, 7.1-essentials_build-www.gyan.dev
		if i := strings.IndexAny(v, "-~+"); i > 0 {
			v = v[:i]
		}
	} else if g := gitRe.FindString(v); g != "" { // a git build: date and commit
		v = g
	} else if len(v) > 24 {
		v = v[:24]
	}
	return "ffmpeg " + v
}
