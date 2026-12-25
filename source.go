package selectivetesting

// changedFile is a file that differs between two versions.
type changedFile struct {
	path   string
	old    []byte // Its old content, if its origin is compared. nil if it didn't exist.
	origin origin
}

// origin says where a changed file comes from, and so what is known about its old version.
type origin int

const (
	listed     origin = iota // From a list of files, which doesn't say what they were like before.
	compared                 // The old content is known.
	unreadable               // The old content should be known, but isn't. What the file may have lost counts as well.
)

// listedFiles returns files that are only known by their path.
func listedFiles(paths []string) []changedFile {
	files := make([]changedFile, 0, len(paths))
	for _, path := range paths {
		files = append(files, changedFile{path: path})
	}
	return files
}
