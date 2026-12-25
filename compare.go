package selectivetesting

import (
	"bytes"
	"cmp"
	"fmt"
	"go/ast"
	"go/build"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
)

// sourceGroup holds both versions of the changed files of a package that are built together: its ordinary files, its test
// files, or its external test package. Moving code from one to another changes when it runs. The files that are not in
// here are the same on both sides.
type sourceGroup struct {
	pkgs     []*packages.Package // Every variant of the package, and its external test package.
	file     string              // One of the files, to tell what kind of group it is.
	old, new []*sourceFile
}

// compareGoFiles adds what changed in the declarations of the Go files whose old content is known. It returns the paths
// of the files that it could compare, resolved like those in the index.
func (fa *FileAnalyzer) compareGoFiles(im *impact, files []changedFile) map[string]bool {
	done := make(map[string]bool)
	groups := make(map[string]*sourceGroup)
	for _, changed := range files {
		file := resolveFile(changed.path)
		if changed.origin != compared || filepath.Ext(file) != ".go" || isSymlink(file) {
			continue
		}
		pkgs := slices.DeleteFunc(slices.Clone(fa.index.folders[filepath.Dir(file)]), func(pkg *packages.Package) bool {
			return !fa.index.inGraph.Has(pkg)
		})
		if len(pkgs) == 0 {
			continue
		}
		ctx, err := fa.buildContext()
		if err != nil {
			im.notes = append(im.notes, fmt.Sprintf("no Go files are compared, because the settings of the go command are unknown: %v", err))
			return nil
		}

		oldFile, err := fa.readOld(ctx, file, changed.old)
		if err != nil {
			continue
		}
		newFile, err := fa.readNew(file)
		if err != nil {
			continue
		}
		done[file] = true

		group := func(source *sourceFile) *sourceGroup {
			key := filepath.Dir(file)
			if strings.HasSuffix(file, "_test.go") {
				key += " test"
				if strings.HasSuffix(source.pkgName, "_test") {
					key += " external"
				}
			}
			if groups[key] == nil {
				groups[key] = &sourceGroup{pkgs: pkgs, file: file}
			}
			return groups[key]
		}
		if oldFile != nil {
			g := group(oldFile)
			g.old = append(g.old, oldFile)
		}
		if newFile != nil {
			g := group(newFile)
			g.new = append(g.new, newFile)
		}
	}
	for _, g := range groups {
		fa.compareGroup(im, g)
	}
	return done
}

// readOld reads the old version of a file. It returns nil if it was no part of its package.
func (fa *FileAnalyzer) readOld(ctx *build.Context, file string, content []byte) (*sourceFile, error) {
	if content == nil {
		return nil, nil
	}
	old := *ctx
	old.OpenFile = func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(content)), nil }
	if included, err := old.MatchFile(filepath.Split(file)); err != nil || !included {
		return nil, err
	}
	source, err := readSource(file, content, fa.packageName)
	if err != nil {
		return nil, err
	}
	if source.usesCgo && !ctx.CgoEnabled {
		return nil, nil // The go command leaves it out too, although no constraint says so.
	}
	return source, nil
}

// readNew reads the current version of a file. It returns nil if it is no part of its package.
func (fa *FileAnalyzer) readNew(file string) (*sourceFile, error) {
	for _, f := range fa.index.files[file] {
		if f.kind != goFile && f.kind != cgoFile || resolveFile(f.path) != file {
			continue
		}
		content, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		return readSource(f.path, content, fa.packageName) // The graph has it by this path.
	}
	return nil, nil
}

// packageName returns the name of the package with an import path, or "" if it is not loaded.
func (fa *FileAnalyzer) packageName(path string) string {
	if path == "C" {
		return path
	}
	if pkgs := fa.loaded.byPath[path]; len(pkgs) > 0 {
		return pkgs[0].Name
	}
	return ""
}

// compareGroup adds what the differences between both versions affect.
func (fa *FileAnalyzer) compareGroup(im *impact, g *sourceGroup) {
	unsure := g.usesCgo() || g.isRenamed() || g.startsInOtherOrder() ||
		!slices.Equal(importedPaths(g.old), importedPaths(g.new)) ||
		!slices.Equal(directives(g.old), directives(g.new))

	for _, change := range g.changes() {
		if change.new != nil {
			d := fa.graph.decls[declID{change.new.file.name, change.new.line, change.new.column}]
			if d != nil {
				im.decls = append(im.decls, d)
			}
			unsure = unsure || d == nil
		}
		// The new version doesn't show what is gone, or what ran at the start.
		unsure = unsure || change.old != nil && (change.new == nil || change.old.isInitialized())
	}
	if unsure {
		fa.addDependents(im, g.pkgs[0], g.file)
	}
}

// usesCgo reports whether a file of either version uses cgo.
func (g *sourceGroup) usesCgo() bool {
	return slices.ContainsFunc(slices.Concat(g.old, g.new), func(file *sourceFile) bool { return file.usesCgo })
}

// isRenamed reports whether the name of the package was another one in an old file.
func (g *sourceGroup) isRenamed() bool {
	return slices.ContainsFunc(g.old, func(file *sourceFile) bool {
		return !slices.ContainsFunc(g.pkgs, func(pkg *packages.Package) bool { return pkg.Name == file.pkgName })
	})
}

// importedPaths returns the import paths of some files, sorted.
func importedPaths(files []*sourceFile) []string {
	var paths []string
	for _, file := range files {
		for _, imported := range file.imports {
			paths = append(paths, imported.path)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

// directives returns the directives of some files that belong to no declaration, sorted.
func directives(files []*sourceFile) []string {
	var all []string
	for _, file := range files {
		all = append(all, file.directives...)
	}
	slices.Sort(all)
	return all
}

// declChange is a declaration that differs. old is nil if it is new, and new is nil if it is gone.
type declChange struct{ old, new *sourceDecl }

// changes returns the declarations that differ. One that only moved to another place or file of the group does not.
func (g *sourceGroup) changes() []declChange {
	byKey := func(files []*sourceFile) map[string][]*sourceDecl {
		decls := make(map[string][]*sourceDecl)
		for _, file := range files {
			for i := range file.decls {
				d := &file.decls[i]
				decls[d.key] = append(decls[d.key], d)
			}
		}
		return decls
	}
	old, current := byKey(g.old), byKey(g.new)

	var changes []declChange
	for key, decls := range current {
		// There can be several init functions, for example.
		left := old[key]
		var differ []*sourceDecl
		for _, d := range decls {
			if i := slices.IndexFunc(left, func(o *sourceDecl) bool { return o.print == d.print }); i >= 0 {
				left = slices.Delete(slices.Clone(left), i, i+1)
			} else {
				differ = append(differ, d)
			}
		}
		for i := range max(len(left), len(differ)) {
			var change declChange
			if i < len(left) {
				change.old = left[i]
			}
			if i < len(differ) {
				change.new = differ[i]
			}
			changes = append(changes, change)
		}
	}
	for key, decls := range old {
		if len(current[key]) == 0 {
			for _, d := range decls {
				changes = append(changes, declChange{old: d})
			}
		}
	}
	return changes
}

// isInitialized reports whether a declaration does something when the program starts: an init function, or a variable
// with a value.
func (d *sourceDecl) isInitialized() bool {
	if spec, ok := d.node.(*ast.ValueSpec); ok {
		return strings.HasPrefix(d.key, "var ") && len(spec.Values) > 0
	}
	return d.key == "func init"
}

// startsInOtherOrder reports whether what both versions initialize is in another order, or in another file. Go
// initializes variables file by file, and then runs the init functions.
func (g *sourceGroup) startsInOtherOrder() bool {
	type step struct{ file, key, print string }
	steps := func(files []*sourceFile) []step {
		var steps []step
		for _, file := range files {
			for i := range file.decls {
				if d := &file.decls[i]; d.isInitialized() {
					steps = append(steps, step{filepath.Base(file.name), d.key, d.print})
				}
			}
		}
		slices.SortStableFunc(steps, func(a, b step) int { return cmp.Compare(a.file, b.file) })
		return steps
	}
	// What only one version has is a difference of its own.
	only := func(steps, others []step) []step {
		return slices.DeleteFunc(slices.Clone(steps), func(a step) bool {
			return !slices.ContainsFunc(others, func(b step) bool { return a.key == b.key && a.print == b.print })
		})
	}
	old, current := steps(g.old), steps(g.new)
	return !slices.Equal(only(old, current), only(current, old))
}

func isSymlink(file string) bool {
	info, err := os.Lstat(file)
	return err == nil && info.Mode()&fs.ModeSymlink != 0
}
