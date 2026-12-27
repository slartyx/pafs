package scanner

import (
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
)

// On a network share every small read is a round trip: taglib reading a fresh MP3 over SMB took
// about a second, one large read of the same bytes about a tenth of that. localCopy therefore
// fetches the parts tag readers look at with a few large reads — the ID3v2 tag or FLAC metadata
// plus the first audio frames at the start, ID3v1/APE at the end — and writes them into a sparse
// local temp file of the same size. taglib then reads that copy; the audio in between is never
// fetched (duration comes from the stream headers and the file size).

const (
	headMin   = 64 << 10 // first frames after the tags (Xing/VBRI/LAME header)
	tailBytes = 64 << 10 // ID3v1, APEv2, Lyrics3
	headMax   = 32 << 20 // tags larger than this (huge embedded art): use the original file
)

// headSize works out how much of the file start the tags take, reading more when needed.
// tagged reports an ID3v2 tag or FLAC metadata: then the end of the file (ID3v1) is not needed,
// which saves a disk seek per file on the NAS.
func headSize(f *os.File, size int64, buf []byte) (need int64, b []byte, tagged bool, err error) {
	n, err := f.ReadAt(buf[:min(int64(len(buf)), size)], 0)
	if err != nil && err != io.EOF {
		return 0, nil, false, err
	}
	b = buf[:n]
	need = int64(headMin)
	switch {
	case len(b) >= 10 && string(b[:3]) == "ID3":
		tagged = true
		tag := int64(b[6]&0x7f)<<21 | int64(b[7]&0x7f)<<14 | int64(b[8]&0x7f)<<7 | int64(b[9]&0x7f)
		tag += 10
		if b[5]&0x10 != 0 { // footer
			tag += 10
		}
		need = tag + headMin
	case len(b) >= 4 && string(b[:4]) == "fLaC":
		tagged = true
		off := int64(4)
		for {
			if off+4 > int64(len(b)) { // block header beyond what we have: read up to it
				more, err := readAt(f, int64(len(b)), off+4-int64(len(b))+headMin, size)
				if err != nil || len(more) == 0 {
					break
				}
				b = append(b, more...)
				continue
			}
			last := b[off]&0x80 != 0
			l := int64(binary.BigEndian.Uint32([]byte{0, b[off+1], b[off+2], b[off+3]}))
			off += 4 + l
			if last || off >= size {
				break
			}
		}
		need = off + headMin
	}
	return min(need, size), b, tagged, nil
}

func readAt(f *os.File, off, n, size int64) ([]byte, error) {
	if off >= size {
		return nil, nil
	}
	n = min(n, size-off)
	b := make([]byte, n)
	m, err := f.ReadAt(b, off)
	if err != nil && err != io.EOF {
		return nil, err
	}
	return b[:m], nil
}

// LocalTagCopy is localCopy for callers outside the scan (embedded covers): a sparse local copy of
// the tag regions of src. ok=false means: read the original.
func LocalTagCopy(src string) (path string, cleanup func(), ok bool) {
	st, err := os.Stat(src)
	if err != nil || !st.Mode().IsRegular() {
		return "", nil, false
	}
	return localCopy(src, st.Size())
}

// localCopy returns a path taglib can read quickly. ok=false means: read the original.
func localCopy(src string, size int64) (path string, cleanup func(), ok bool) {
	f, err := os.Open(src)
	if err != nil {
		return "", nil, false
	}
	defer f.Close()
	need, head, tagged, err := headSize(f, size, make([]byte, headMin))
	if err != nil || need > headMax {
		return "", nil, false
	}
	if tagged && need < size { // no tail read: ID3v1/APE only matter when there is no ID3v2/FLAC tag
		if int64(len(head)) < need {
			more, err := readAt(f, int64(len(head)), need-int64(len(head)), size)
			if err != nil {
				return "", nil, false
			}
			head = append(head, more...)
		}
		return writeSparse(src, head, nil, 0, size)
	}
	if int64(len(head)) < need { // the rest of the head in one read
		more, err := readAt(f, int64(len(head)), need-int64(len(head)), size)
		if err != nil {
			return "", nil, false
		}
		head = append(head, more...)
	}
	var tail []byte
	tailOff := size - tailBytes
	if tailOff > int64(len(head)) {
		if tail, err = readAt(f, tailOff, tailBytes, size); err != nil {
			return "", nil, false
		}
	} else if int64(len(head)) < size { // small file: head and tail overlap, take all of it
		more, err := readAt(f, int64(len(head)), size-int64(len(head)), size)
		if err != nil {
			return "", nil, false
		}
		head = append(head, more...)
	}
	return writeSparse(src, head, tail, tailOff, size)
}

// writeSparse writes head and tail into a temp file of the given size; the gap stays a hole.
func writeSparse(src string, head, tail []byte, tailOff, size int64) (path string, cleanup func(), ok bool) {
	tmp, err := os.CreateTemp("", "pafs-*"+filepath.Ext(src))
	if err != nil {
		return "", nil, false
	}
	cleanup = func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}
	if _, err := tmp.WriteAt(head, 0); err != nil {
		cleanup()
		return "", nil, false
	}
	if len(tail) > 0 {
		if _, err := tmp.WriteAt(tail, tailOff); err != nil {
			cleanup()
			return "", nil, false
		}
	}
	if err := tmp.Truncate(size); err != nil { // same size, the gap stays a hole
		cleanup()
		return "", nil, false
	}
	return tmp.Name(), cleanup, true
}
