package selectivetesting

import (
	"go/version"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ezraisw/go-selectivetesting/internal/changes"
	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/packages"
)

// compareModuleFile adds the dependents of the modules that differ between both versions of go.mod, go.sum or
// vendor/modules.txt. It returns false if the difference can affect everything.
func (fa *FileAnalyzer) compareModuleFile(im *impact, file changes.File) bool {
	if file.Origin != changes.Compared {
		return false
	}
	current, err := os.ReadFile(file.Path)
	if err != nil && !os.IsNotExist(err) {
		return false
	}

	var modules map[string]bool
	ok := true
	switch filepath.Base(file.Path) {
	case "go.mod":
		modules, ok = differentRequirements(file.Old, current)
		// In a workspace, the versions depend on all of its modules.
		ok = ok && workspaceFile(fa.index.dir) == ""
	case "go.sum":
		modules, ok = differentHashes(file.Old, current)
	default:
		// The changes in vendor/modules.txt that matter are also in go.mod, or in the vendored files.
	}
	if !ok {
		return false
	}
	for path, pkgs := range fa.loaded.byPath {
		if slices.ContainsFunc(pkgs, func(pkg *packages.Package) bool { return pkg.Module != nil && modules[pkg.Module.Path] }) {
			im.dependents = append(im.dependents, path)
		}
	}
	return true
}

// differentRequirements returns the modules that only one version of a go.mod file requires, or in another version. It
// returns false if anything else differs that matters, or if the files don't list everything that they require.
func differentRequirements(old, current []byte) (map[string]bool, bool) {
	oldFile, err := modfile.Parse("go.mod", old, nil)
	if err != nil {
		return nil, false
	}
	currentFile, err := modfile.Parse("go.mod", current, nil)
	if err != nil || !listsEverything(oldFile) || !listsEverything(currentFile) ||
		!slices.Equal(otherStatements(oldFile), otherStatements(currentFile)) {
		return nil, false
	}

	versions := func(file *modfile.File) map[string]string {
		versions := make(map[string]string)
		for _, require := range file.Require {
			versions[require.Mod.Path] = require.Mod.Version
		}
		return versions
	}
	return differentKeys(versions(oldFile), versions(currentFile), true), true
}

// listsEverything reports whether a go.mod file lists every module that is needed for the packages and tests of its own,
// also the ones that others need. That is so since Go 1.17.
func listsEverything(file *modfile.File) bool {
	return file.Go != nil && version.Compare("go"+file.Go.Version, "go1.17") >= 0
}

// otherStatements returns what a go.mod file says apart from its requirements, independent of the form and the order.
func otherStatements(file *modfile.File) []string {
	var statements []string
	add := func(tokens ...string) {
		// Other modules can't use a retracted version, but nothing changes for this one.
		if verb := tokens[0]; verb != "require" && verb != "retract" {
			statements = append(statements, strings.Join(tokens, " "))
		}
	}
	for _, statement := range file.Syntax.Stmt {
		switch statement := statement.(type) {
		case *modfile.Line:
			add(statement.Token...)
		case *modfile.LineBlock:
			for _, line := range statement.Line {
				add(slices.Concat(statement.Token, line.Token)...)
			}
		}
	}
	slices.Sort(statements)
	return statements
}

// differentHashes returns the modules that have another hash in go.sum although their version is the same. Hashes that
// only one side has belong to a change in go.mod. It returns false if one of the files can't be read.
func differentHashes(old, current []byte) (map[string]bool, bool) {
	read := func(content []byte) (map[string]string, bool) {
		hashes := make(map[string]string) // By module and version.
		for line := range strings.SplitSeq(string(content), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			if len(fields) != 3 {
				return nil, false
			}
			hashes[fields[0]+" "+fields[1]] += fields[2] + " "
		}
		return hashes, true
	}
	oldHashes, ok := read(old)
	if !ok {
		return nil, false
	}
	currentHashes, ok := read(current)
	if !ok {
		return nil, false
	}
	modules := make(map[string]bool)
	for key := range differentKeys(oldHashes, currentHashes, false) {
		module, _, _ := strings.Cut(key, " ")
		modules[module] = true
	}
	return modules, true
}

// differentKeys returns the keys with another value in both maps, and if onlyOne is set, also those that only one has.
func differentKeys(a, b map[string]string, onlyOne bool) map[string]bool {
	different := make(map[string]bool)
	for key, value := range a {
		if other, ok := b[key]; ok && other != value || !ok && onlyOne {
			different[key] = true
		}
	}
	for key := range b {
		if _, ok := a[key]; !ok && onlyOne {
			different[key] = true
		}
	}
	return different
}
