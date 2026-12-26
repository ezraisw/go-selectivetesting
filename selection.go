package selectivetesting

import "go/token"

// testID identifies a test by the import path of its tested package and its name.
type testID struct{ pkg, name string }

func (id testID) String() string { return id.pkg + "." + id.name }

// impact is what a change affects directly, and so where the search for tests starts.
type impact struct {
	decls      []*decl  // Follow these.
	packages   []string // All tests of these packages.
	dependents []string // All tests of these packages, and of every package that depends on them.
	everything []string // The reasons to select everything.
	notes      []string // What else the user should know.
}

// follow returns the tests that im affects.
func (fa *FileAnalyzer) follow(im impact) map[testID]struct{} {
	tests := make(map[testID]struct{})
	if len(im.everything) > 0 {
		for pkg := range fa.testNames {
			fa.addPackageTests(tests, pkg)
		}
		return tests
	}

	// Code in a test file is only part of the test binary of its own package. What is found through it can only affect
	// the tests of that package, which is only then. It is "" for everything else.
	type place struct {
		decl *decl
		only string
	}
	type step struct {
		place
		depth int
	}

	var queue []step
	seen := make(map[place]struct{})
	add := func(p place, depth int) {
		if p.decl.inTest {
			if p.only != "" && p.only != p.decl.pkg {
				return
			}
			p.only = p.decl.pkg
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		queue = append(queue, step{p, depth})
	}
	for _, d := range im.decls {
		add(place{d, ""}, 0)
	}

	for _, pkg := range im.packages {
		fa.addPackageTests(tests, pkg)
	}
	for _, pkg := range im.dependents {
		fa.addDependentTests(tests, pkg)
	}
	added := make(map[string]bool) // The packages whose dependents are in tests.
	for i := 0; i < len(queue); i++ {
		d, only, depth := queue[i].decl, queue[i].only, queue[i].depth
		if d.test {
			tests[testID{d.pkg, d.name}] = struct{}{}
		}
		// A type is also reached from its methods, which don't change the header for assembly.
		breaksBuild := d.inAssembly && (depth == 0 || d.kind == token.CONST)
		if d.testMain || d.startup || d.unseen || breaksBuild {
			if only != "" {
				fa.addPackageTests(tests, only)
			} else if !added[d.pkg] {
				added[d.pkg] = true
				fa.addDependentTests(tests, d.pkg)
			}
		}

		if fa.depth > 0 && depth >= fa.depth {
			continue
		}
		for user := range d.usedBy {
			add(place{user, only}, depth+1)
		}
	}
	return tests
}

func (fa *FileAnalyzer) addPackageTests(tests map[testID]struct{}, pkg string) {
	for name := range fa.testNames[pkg] {
		tests[testID{pkg, name}] = struct{}{}
	}
}

func (fa *FileAnalyzer) addDependentTests(tests map[testID]struct{}, pkg string) {
	for _, dependent := range fa.loaded.dependents(pkg) {
		fa.addPackageTests(tests, dependent)
	}
}
