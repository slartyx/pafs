// Package version is the release of plain.audio.fs (e.g. 0.5, 0.5.1, 0.6; scripts/bump.ps1 sets
// it).
//
// The number lives in the file VERSION at the repository root, the single source of truth. Builds
// pass it in: go build -ldflags "-X plainaudiofs/internal/version.Number=$(cat VERSION)". A
// development run without that flag finds the file by walking up from the working directory.
package version

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Name is the display name.
const Name = "plain.audio.fs"

// Source is where the code lives (PAFS_SOURCE_URL overrides it for forks).
const Source = "https://github.com/slartyx/pafs"

// Number is set at build time; see the package comment.
var Number string

var once sync.Once

// String is the version, e.g. "0.5" or "0.5.1", or "dev" when neither the build nor a VERSION file says.
func String() string {
	once.Do(func() {
		if Number == "" {
			Number = fromFile()
		}
		if Number == "" {
			Number = "dev"
		}
	})
	return Number
}

func fromFile() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for range 5 {
		if b, err := os.ReadFile(filepath.Join(dir, "VERSION")); err == nil {
			return strings.TrimSpace(string(b))
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}
