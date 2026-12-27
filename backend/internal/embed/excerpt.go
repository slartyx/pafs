package embed

import (
	"bytes"
	"errors"
	"io"
	"os"
	"time"
)

// errNotFLAC is permanent: reading the file again will not help.
var errNotFLAC = errors.New("not a FLAC file with STREAMINFO first")

const (
	formatFLAC int16 = 2
	// where the excerpt sits: 40 % into the file (past most intros, usually in the main part)
	excerptAt = 0.4
	margin    = 32 << 10 // a little extra so the decoder finds whole frames at both ends
)

// readExcerpt reads about `want` of audio from the middle of a file with ONE read, so a share
// sees one request of ~1 MB per track instead of the whole file. MP3 frames resync on their
// own; for FLAC the 42-byte STREAMINFO header is put in front of the chunk.
func readExcerpt(path string, format int16, size int64, durMs, kbps int, want time.Duration) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var head []byte
	if format == formatFLAC {
		head = make([]byte, 42)
		if _, err := io.ReadFull(f, head); err != nil {
			return nil, err
		}
		// "fLaC", then the first metadata block must be STREAMINFO (type 0, 34 bytes)
		if !bytes.Equal(head[:4], []byte("fLaC")) || head[4]&0x7f != 0 || head[5] != 0 || head[6] != 0 || head[7] != 34 {
			return nil, errNotFLAC
		}
		head[4] |= 0x80 // mark it as the last metadata block: pictures etc. are not needed
	}

	n := int64(bytesPerSec(format, size, durMs, kbps)*want.Seconds()) + margin
	if n >= size-int64(len(head))-margin { // short file: take all of it
		if format == formatFLAC {
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return nil, err
			}
		}
		return io.ReadAll(io.LimitReader(f, 64<<20))
	}
	off := int64(float64(size)*excerptAt) - n/2
	off = max(off, int64(len(head)))
	off = min(off, size-n)
	buf := make([]byte, len(head)+int(n))
	copy(buf, head)
	k, err := f.ReadAt(buf[len(head):], off)
	if err != nil && !(errors.Is(err, io.EOF) && k > 0) {
		return nil, err
	}
	return buf[:len(head)+k], nil
}

func bytesPerSec(format int16, size int64, durMs, kbps int) float64 {
	switch {
	case format != formatFLAC && kbps > 0:
		return float64(kbps) * 125
	case durMs > 0:
		return float64(size) * 1000 / float64(durMs)
	case format == formatFLAC:
		return 110_000 // ~880 kbit/s, typical 16/44.1 FLAC
	default:
		return 40_000 // 320 kbit/s
	}
}
