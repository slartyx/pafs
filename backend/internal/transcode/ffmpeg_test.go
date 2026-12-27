package transcode

import "testing"

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]string{
		"ffmpeg version 6.1.1-3ubuntu5 Copyright (c) 2000-2023":                        "ffmpeg 6.1.1",
		"ffmpeg version n7.1 Copyright":                                                "ffmpeg 7.1",
		"ffmpeg version 7.1-essentials_build-www.gyan.dev Copyright":                   "ffmpeg 7.1",
		"ffmpeg version 2025-01-02-git-abc123-essentials_build-www.gyan.dev Copyright": "ffmpeg 2025-01-02-git-abc123",
		"garbage": "ffmpeg",
	} {
		if got := parseVersion(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestDetectMissing(t *testing.T) {
	if f := Detect("/nonexistent/ffmpeg"); f != nil {
		t.Fatalf("got %+v", f)
	}
}
