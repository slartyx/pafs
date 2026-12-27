// Package fsx resolves directory entries the way plain.audio.fs needs them on Windows shares.
package fsx

import (
	"io/fs"
	"os"
	"path/filepath"
)

// EntryType is the type of a directory entry after following links. Windows junctions (NTFS
// mount points, e.g. a "vfs" folder of junctions on a Windows share) are reported by os.ReadDir as
// ModeIrregular since Go 1.23; they are always followed, like Explorer and SMB do. Symbolic links
// are followed only when followSymlinks is set. A link that cannot be resolved returns err.
func EntryType(dir string, e fs.DirEntry, followSymlinks bool) (fs.FileMode, error) {
	t := e.Type()
	follow := t&fs.ModeIrregular != 0 || (t&fs.ModeSymlink != 0 && followSymlinks)
	if !follow {
		return t, nil
	}
	st, err := os.Stat(filepath.Join(dir, e.Name()))
	if err != nil {
		return t, err
	}
	return st.Mode().Type(), nil
}

// IsDir: EntryType says directory.
func IsDir(dir string, e fs.DirEntry, followSymlinks bool) bool {
	t, err := EntryType(dir, e, followSymlinks)
	return err == nil && t.IsDir()
}
