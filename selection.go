package selectivetesting

// testID identifies a test by the import path of its tested package and its name.
type testID struct{ pkg, name string }

func (id testID) String() string { return id.pkg + "." + id.name }

// impact is what a change affects directly, and so where the search for tests starts.
type impact struct {
	decls      []*decl  // Follow these.
	packages   []string // All tests of these packages.
	dependents []string // All tests of these packages, and of every package that depends on them.
	everything []string // The reasons to select everything.
}

// follow returns the tests that im affects.
func (fa *FileAnalyzer) follow(im impact) map[testID]struct{} {
	tests, _ := fa.search(im)
	return tests
}

// search returns the tests that im affects. If these are all tests because it can't tell which ones, it also returns the
// reasons.
func (fa *FileAnalyzer) search(im impact) (tests map[testID]struct{}, everything []string) {
	tests = make(map[testID]struct{})
	selectEverything := func(reasons []string) (map[testID]struct{}, []string) {
		for pkg := range fa.testNames {
			fa.addPackageTests(tests, pkg)
		}
		return tests, reasons
	}
	if len(im.everything) > 0 {
		return selectEverything(im.everything)
	}

	type step struct {
		decl  *decl
		depth int
	}

	var queue []step
	seen := make(map[*decl]struct{})
	add := func(d *decl, depth int) {
		if _, ok := seen[d]; !ok {
			seen[d] = struct{}{}
			queue = append(queue, step{d, depth})
		}
	}
	for _, d := range im.decls {
		add(d, 0)
	}

	for _, pkg := range im.packages {
		fa.addPackageTests(tests, pkg)
	}
	for _, pkg := range im.dependents {
		fa.addDependentTests(tests, pkg)
	}
	started := make(map[string]bool) // The packages whose startup code is affected.
	for i := 0; i < len(queue); i++ {
		d, depth := queue[i].decl, queue[i].depth
		if d.everything != "" {
			return selectEverything([]string{d.everything})
		}
		if d.test {
			tests[testID{d.pkg, d.name}] = struct{}{}
		}
		if d.testMain || d.startup && d.inTest {
			fa.addPackageTests(tests, d.pkg)
		} else if d.startup && !started[d.pkg] {
			started[d.pkg] = true
			fa.addDependentTests(tests, d.pkg)
		}

		if fa.depth > 0 && depth >= fa.depth {
			continue
		}
		for user := range d.usedBy {
			add(user, depth+1)
		}
	}
	return tests, nil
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
