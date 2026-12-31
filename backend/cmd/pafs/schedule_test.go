package main

import (
	"testing"
	"time"

	"plainaudiofs/internal/scanner"
)

func TestScanPlan(t *testing.T) {
	start := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	const h = time.Hour
	for _, c := range []struct {
		name         string
		scan, full   time.Duration // last scans, before (-) or after the start; 0 = never
		quickI, fulI time.Duration
		now          time.Duration
		want         scanner.Mode
	}{
		{"off", -99 * h, -99 * h, 0, 0, 99 * h, ""},
		{"never scanned: from the start", 0, 0, 12 * h, 0, 11 * h, ""},
		{"never scanned: due", 0, 0, 12 * h, 0, 12 * h, scanner.Quick},
		{"a restart does not start the interval over", -8 * h, 0, 12 * h, 0, 4 * h, scanner.Quick},
		{"not right after the start", -20 * h, 0, 12 * h, 0, 9 * time.Minute, ""},
		{"overdue after the start", -20 * h, 0, 12 * h, 0, 10 * time.Minute, scanner.Quick},
		{"full goes first", -20 * h, -200 * h, 12 * h, 168 * h, h, scanner.Full},
		{"full by hand counts for both", h, h, 12 * h, 168 * h, 12 * h, ""},
	} {
		p := scanPlan{start: start}
		at := func(d time.Duration) (t time.Time) {
			if d != 0 {
				t = start.Add(d)
			}
			return t
		}
		p.seen(at(c.scan), at(c.full))
		if got := p.due(start.Add(c.now), c.quickI, c.fulI); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
