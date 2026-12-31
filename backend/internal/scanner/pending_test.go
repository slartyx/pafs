package scanner

import (
	"slices"
	"testing"
)

func TestPendingDirs(t *testing.T) {
	p := newPendingDirs()
	want := func(what string, ids []int64, vals []int16) {
		t.Helper()
		gi, gv := p.take()
		if !slices.Equal(gi, ids) || !slices.Equal(gv, vals) {
			t.Fatalf("%s: %v %v, want %v %v", what, gi, gv, ids, vals)
		}
	}

	p.start(1, pendingScans) // new dir with two files
	p.add(1, 2)
	p.done(1)
	p.done(1)
	want("one file is missing", nil, nil)
	p.done(1)
	want("complete", []int64{1}, []int16{0})

	for left := pendingScans; left > 0; left-- { // a file that can never be read
		p.start(2, left)
		p.unread(2)
		p.done(2)
		want("unreadable", []int64{2}, []int16{left - 1})
	}

	p.start(3, 0) // counted as complete, but a full scan finds a file
	if !p.mark(3) || p.mark(3) {
		t.Fatal("want the first queued file, and only that one, to mark the dir")
	}
	p.add(3, 1)
	p.done(3)
	p.done(3)
	want("marked", []int64{3}, []int16{0})

	p.start(4, 0) // nothing to do: nothing to store
	p.done(4)
	want("unchanged", nil, nil)

	p.start(5, pendingScans) // merged library: the second root reopens the dir before the first was stored
	p.done(5)
	p.start(5, pendingScans)
	want("reopened", nil, nil)
}
