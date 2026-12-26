// Package changes finds the files that differ between two versions, and what they were like before. It knows nothing about
// packages and tests.
package changes

import "strings"

// File is a file that differs between two versions.
type File struct {
	Path   string
	Old    []byte // Its old content, if Origin is Compared. nil if it didn't exist, or if the content is of no use.
	Origin Origin
}

// Origin says where a changed file comes from, and so what is known about its old version.
type Origin int

const (
	Listed     Origin = iota // From a list of files, which doesn't say what they were like before.
	Compared                 // The old content is known.
	Unreadable               // The old content should be known, but isn't. What the file may have lost counts as well.
)

// FromList returns files that are only known by their path.
func FromList(paths []string) []File {
	files := make([]File, 0, len(paths))
	for _, path := range paths {
		files = append(files, File{Path: path})
	}
	return files
}

// needsContent reports whether the old content of a file is of any use. All others are only known by their path.
func needsContent(path string) bool {
	name := path[strings.LastIndex(path, "/")+1:]
	return strings.HasSuffix(name, ".go") || name == "go.mod" || name == "go.sum"
}
