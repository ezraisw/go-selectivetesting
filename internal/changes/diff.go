package changes

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ezraisw/go-selectivetesting/internal/patch"
	"github.com/ezraisw/go-selectivetesting/internal/util"
)

// FromDiff returns the files in a unified diff. The files on disk are the new version, and the old one comes from undoing
// the diff. The paths in it are relative to baseDir.
func FromDiff(diff []byte, baseDir string) ([]File, error) {
	parsed, err := patch.Parse(diff)
	if err != nil {
		return nil, err
	}
	base, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}
	path := func(name string) string {
		if name = filepath.FromSlash(name); filepath.IsAbs(name) {
			return name
		}
		return filepath.Join(base, name)
	}

	created := make(map[string]bool)
	for _, f := range parsed {
		created[f.New] = true
	}
	// A file system can take "A.go" and "a.go" for the same file. Then it exists under its old name too.
	sameFile := func(f patch.File) bool {
		old, err1 := os.Stat(path(f.Old))
		current, err2 := os.Stat(path(f.New))
		return strings.EqualFold(f.Old, f.New) && err1 == nil && err2 == nil && os.SameFile(old, current)
	}
	var files []File
	for _, f := range parsed {
		if f.New != "" && !util.Exists(path(f.New)) {
			return nil, fmt.Errorf("the diff doesn't match: %s doesn't exist. The paths of a diff are relative to -relativepath", f.New)
		}
		if f.Old != "" && !created[f.Old] && util.Exists(path(f.Old)) && !sameFile(f) {
			return nil, fmt.Errorf("the diff deletes %s, but it still exists", f.Old)
		}

		var old []byte
		origin := Compared
		switch {
		case f.Special || f.Binary && (needsContent(f.Old) || needsContent(f.New)):
			origin = Unreadable
		case f.Old != "" && needsContent(f.Old):
			var current []byte
			if f.New != "" {
				if current, err = os.ReadFile(path(f.New)); err != nil {
					return nil, err
				}
			}
			if old, err = f.Undo(current); err != nil {
				return nil, fmt.Errorf("the diff doesn't match %s: %w", cmp.Or(f.New, f.Old), err)
			}
		}
		if f.Old != "" {
			files = append(files, File{path(f.Old), old, origin})
		}
		if f.New != "" && f.New != f.Old {
			files = append(files, File{Path: path(f.New), Origin: origin})
		}
	}
	return files, nil
}
