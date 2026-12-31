package scanner

import (
	"context"
	"sync"
)

// pendingScans: a new or changed dir gets this folders.files_pending together with its date, and
// loses it once its files are in the index and its subdirs were visited. A scan that is stopped or
// killed in between leaves it, so the next quick scan reads the dir again. When a file could not be
// read the number goes down by one per scan: a file on a bad sector is not tried forever.
const pendingScans int16 = 3

// pendingDirs counts what is still to be done for the dirs of a running scan. Work that a stopped
// scan drops is simply never reported as finished.
type pendingDirs struct {
	mu     sync.Mutex
	open   map[int64]*openDir
	closed map[int64]int16 // finished dirs and their new files_pending, not stored yet
}

type openDir struct {
	left   int   // the dir itself, queued files, unvisited subdirs
	stored int16 // files_pending in the database
	unread bool  // something in it could not be read
}

func newPendingDirs() *pendingDirs {
	return &pendingDirs{open: map[int64]*openDir{}, closed: map[int64]int16{}}
}

// start opens a dir (stored = its files_pending). A merged library comes here once per root.
func (p *pendingDirs) start(id int64, stored int16) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.closed, id)
	d := p.open[id]
	if d == nil {
		d = &openDir{}
		p.open[id] = d
	}
	d.left++
	d.stored = max(d.stored, stored)
}

// add announces n more pieces of work for an open dir.
func (p *pendingDirs) add(id int64, n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d := p.open[id]; d != nil {
		d.left += n
	}
}

// mark is called before a file is queued. It returns true when files_pending has to be stored first
// (a full scan found a missing or changed file in a dir that counted as complete).
func (p *pendingDirs) mark(id int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	d := p.open[id]
	if d == nil || d.stored > 0 {
		return false
	}
	d.stored = pendingScans
	return true
}

// unread notes that something in the dir could not be read.
func (p *pendingDirs) unread(id int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d := p.open[id]; d != nil {
		d.unread = true
	}
}

// done finishes one piece of work; the last one closes the dir.
func (p *pendingDirs) done(id int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d := p.open[id]
	if d == nil {
		return
	}
	if d.left--; d.left > 0 {
		return
	}
	delete(p.open, id)
	if d.stored == 0 {
		return
	}
	if d.unread {
		p.closed[id] = d.stored - 1
	} else {
		p.closed[id] = 0
	}
}

// take returns the closed dirs that are not stored yet.
func (p *pendingDirs) take() (ids []int64, vals []int16) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, v := range p.closed {
		ids, vals = append(ids, id), append(vals, v)
	}
	clear(p.closed)
	return ids, vals
}

// storePending writes files_pending of the dirs finished since the last call.
func (r *run) storePending(ctx context.Context) error {
	ids, vals := r.pending.take()
	if len(ids) == 0 {
		return nil
	}
	_, err := r.s.pool.Exec(ctx, `UPDATE folders f SET files_pending = v.n
		FROM unnest($1::bigint[], $2::smallint[]) AS v(id, n) WHERE f.id = v.id AND f.files_pending <> v.n`, ids, vals)
	return err
}
