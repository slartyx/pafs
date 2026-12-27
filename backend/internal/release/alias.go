package release

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"

	"plainaudiofs/internal/normalize"
)

// Aliases maps label names to label folders, read from a label alias file:
// one "Labelname=FolderName or CODE" per line, ";" starts a comment line.
// Keys are normalize.SameKey of the label name, values the target as written.
type Aliases map[string]string

// LoadAliases reads an alias file.
func LoadAliases(path string) (Aliases, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseAliases(f)
}

// ParseAliases reads the alias file format. UTF-8 and Windows-1252 files both work.
func ParseAliases(r io.Reader) (Aliases, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) {
		if d, err := charmap.Windows1252.NewDecoder().Bytes(data); err == nil {
			data = d
		}
	}
	a := Aliases{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, ";") {
			continue
		}
		name, target, ok := strings.Cut(l, "=")
		target = strings.TrimSpace(target)
		k := normalize.SameKey(name)
		if !ok || k == "" || normalize.SameKey(target) == "" {
			continue
		}
		a[k] = target
	}
	return a, sc.Err()
}

// Resolve maps a label name through the aliases. It returns the label folder the alias target
// names (see LabelFolders.Find), or the target itself when no such folder exists.
func (a Aliases) Resolve(label string, folders *LabelFolders) (name, code string, ok bool) {
	t, ok := a[normalize.SameKey(label)]
	if !ok {
		return "", "", false
	}
	if dir, found := folders.Find(t); found {
		name, code = LabelFolder(dir)
		return name, code, true
	}
	name, code = LabelFolder(t)
	return name, code, true
}

// LabelFolders finds label folders (Ninja_Tune_(ZEN)) by folder name or code.
type LabelFolders struct {
	byName map[string]string   // SameKey of the folder name, with and without the code -> folder
	byCode map[string][]string // SameKey of each code part (ZEN, or AB and CD in AB_CD) -> folders
}

func NewLabelFolders(dirs []string) *LabelFolders {
	f := &LabelFolders{byName: map[string]string{}, byCode: map[string][]string{}}
	for _, d := range dirs {
		name, code := LabelFolder(d)
		for _, k := range []string{normalize.SameKey(d), normalize.SameKey(name)} {
			if _, dup := f.byName[k]; k != "" && !dup {
				f.byName[k] = d
			}
		}
		for _, c := range strings.Split(code, "_") {
			if k := normalize.SameKey(c); len(k) >= 3 {
				f.byCode[k] = append(f.byCode[k], d)
			}
		}
	}
	return f
}

// Find returns the folder whose name or code normalizes like target. A code shared by
// several folders matches none of them.
func (f *LabelFolders) Find(target string) (string, bool) {
	if f == nil {
		return "", false
	}
	k := normalize.SameKey(target)
	if d, ok := f.byName[k]; ok {
		return d, true
	}
	if ds := f.byCode[k]; len(ds) == 1 {
		return ds[0], true
	}
	return "", false
}
