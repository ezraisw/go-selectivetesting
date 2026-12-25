package util

import (
	"path"
	"strings"
)

// MatchFilePattern reports whether a file matches a pattern. The path is relative and separated by slashes.
//
// A pattern without a slash matches the name of the file, one that ends in "/..." matches everything below that folder,
// and any other matches the whole path.
func MatchFilePattern(pattern, relPath string) bool {
	if folder, ok := strings.CutSuffix(pattern, "/..."); ok {
		return strings.HasPrefix(relPath, folder+"/")
	}
	if !strings.Contains(pattern, "/") {
		relPath = path.Base(relPath)
	}
	matched, err := path.Match(pattern, relPath)
	return err == nil && matched
}
