package selectivetesting

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// copyPlayground returns the folder of a copy of the playground, with some files added.
func copyPlayground(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(playgroundPath(t))); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func loadShop(t *testing.T, dir string, options ...Option) *FileAnalyzer {
	t.Helper()
	fa := NewFileAnalyzer(playgroundPkg, nil, append([]Option{WithModuleDir(dir)}, options...)...)
	if err := fa.Load(); err != nil {
		t.Fatal(err)
	}
	return fa
}

// sharedPlayground returns an analyzer with its own options, without loading the playground again. The patterns can't be
// changed this way.
func sharedPlayground(t *testing.T, changed []string, options ...Option) *FileAnalyzer {
	t.Helper()
	fa := NewFileAnalyzer(playgroundPkg, changed, options...)
	if _, err := fa.findChanges(); err != nil {
		t.Fatal(err)
	}
	fa.setLoaded(loadPlayground(t).loaded)
	return fa
}

func testOf(pkg, name string) string {
	return "package " + pkg + "\n\nimport \"testing\"\n\nfunc " + name + "(t *testing.T) {}\n"
}

func TestDetermineTests_ChangedFiles(t *testing.T) {
	t.Parallel()

	embedding := map[string]string{
		"sqls/sqls.go":      "package sqls\n\nimport \"embed\"\n\n//go:embed sql/*.sql all:more \"with space.sql\"\nvar files embed.FS\n\nfunc Files() embed.FS { return files }\n",
		"sqls/sqls_test.go": "package sqls\n\nimport \"testing\"\n\nfunc TestFiles(t *testing.T) { Files() }\n\nfunc TestOther(t *testing.T) {}\n",
		"sqls/sql/one.sql":  "one", "sqls/more/_hidden.sql": "hidden", "sqls/with space.sql": "x",
	}
	const everything = "*"
	tests := []struct {
		name     string
		files    map[string]string // Added to the playground.
		prepare  func(t *testing.T, dir string)
		patterns []string
		options  []Option
		changed  string
		want     []string // Tests, packages ending in a dot, or everything.
	}{
		// Go files.
		{name: "deleted Go file", changed: "shipping/gone.go", want: []string{"shipping."}},
		{name: "deleted Go file in a folder without a package", changed: "nowhere/gone.go", want: nil},
		{
			name:    "Go file excluded by build constraints",
			files:   map[string]string{"shipping/never.go": "//go:build never\n\npackage shipping\n"},
			changed: "shipping/never.go",
			want:    []string{"shipping."},
		},
		{
			name:     "Go file of a package that nothing depends on",
			patterns: []string{"./money"},
			changed:  "shipping/cost.go",
			want:     nil,
		},
		{
			name: "vendored package",
			prepare: func(t *testing.T, dir string) {
				cmd := exec.Command("go", "mod", "vendor")
				cmd.Dir = dir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("go mod vendor: %v\n%s", err, out)
				}
			},
			changed: "vendor/example.com/rates/rates.go",
			want:    []string{"shipping."},
		},

		// Embedded files.
		{name: "embedded file", files: embedding, changed: "sqls/sql/one.sql", want: []string{"sqls.TestFiles"}},
		{name: "deleted embedded file", files: embedding, changed: "sqls/sql/two.sql", want: []string{"sqls.TestFiles"}},
		{name: "file in an embedded folder", files: embedding, changed: "sqls/more/_hidden.sql", want: []string{"sqls.TestFiles"}},
		{name: "quoted pattern", files: embedding, changed: "sqls/with space.sql", want: []string{"sqls.TestFiles"}},
		{name: "deleted file that was not embedded", files: embedding, changed: "sqls/gone.yaml", want: []string{everything}},
		{
			name: "embedded file on the ignore list",
			files: map[string]string{
				"readme.go":      "package shop\n\nimport _ \"embed\"\n\n//go:embed README.md\nvar Readme string\n",
				"readme_test.go": "package shop\n\nimport \"testing\"\n\nfunc TestReadme(t *testing.T) { _ = Readme }\n",
			},
			changed: "README.md",
			want:    []string{"shop.TestReadme"},
		},

		// Test data.
		{
			name: "testdata above the packages",
			files: map[string]string{
				"internal/testdata/x.txt": "x",
				"internal/a/a_test.go":    testOf("a", "TestA"), "internal/b/b_test.go": testOf("b", "TestB"),
			},
			changed: "internal/testdata/x.txt",
			want:    []string{"internal/a.", "internal/b."},
		},
		{
			name:    "go.mod below testdata",
			files:   map[string]string{"testdata/module/go.mod": "module example.com/other\n"},
			changed: "testdata/module/go.mod",
			want:    []string{"shop."},
		},

		// Modules.
		{name: "go.sum", changed: "go.sum", want: []string{everything}},
		{name: "go.work", changed: "go.work", want: []string{everything}},
		{name: "go.mod of a local replace", changed: "plugins/go.mod", want: []string{everything}},
		{name: "unknown file of a module that is used", changed: "plugins/notes.txt", want: []string{"shop."}},
		{name: "ignored file of a module that is used", changed: "plugins/README.md", want: nil},
		{
			name:    "file of a module that is not used",
			files:   map[string]string{"unused/go.mod": "module example.com/unused\n"},
			changed: "unused/notes.txt",
			want:    nil,
		},
		{name: "file outside the module", changed: "../notes.txt", want: nil},

		// Configuration, and everything else.
		{name: "no rule", changed: "Makefile", want: []string{everything}},
		{name: "ignored by an option", options: []Option{WithIgnore("*.yaml")}, changed: "config.yaml", want: nil},
		{name: "default ignore list stays", options: []Option{WithIgnore("*.yaml")}, changed: "README.md", want: nil},
		{
			name: "miscUsages",
			options: []Option{WithMiscUsages(MiscUsage{
				Regexp: regexp.MustCompile(`config\.yaml$`),
				UsedBy: []MiscUser{{PkgPath: playgroundPkg + "/shipping", FileNames: []string{"cost.go"}}},
			})},
			changed: "config.yaml",
			want:    []string{"shipping."},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var (
				dir = playgroundPath(t)
				fa  *FileAnalyzer
			)
			if tt.files == nil && tt.prepare == nil && tt.patterns == nil {
				fa = sharedPlayground(t, nil, tt.options...)
			} else {
				dir = copyPlayground(t, tt.files)
				if tt.prepare != nil {
					tt.prepare(t, dir)
				}
				options := tt.options
				if tt.patterns != nil {
					options = append(options, WithPatterns(tt.patterns...))
				}
				fa = loadShop(t, dir, options...)
			}

			want := make(map[testID]struct{})
			for _, item := range tt.want {
				i := strings.LastIndex(item, ".")
				for pkg, names := range fa.testNames {
					for name := range names {
						isPkg := i >= 0 && pkg == strings.TrimSuffix(playgroundPkg+"/"+strings.TrimPrefix(item[:i], "shop"), "/")
						if item == everything || isPkg && (item[i+1:] == "" || item[i+1:] == name) {
							want[testID{pkg, name}] = struct{}{}
						}
					}
				}
			}
			if len(want) == 0 && len(tt.want) > 0 {
				t.Fatalf("%q names no test", tt.want)
			}
			selected := selectPaths(fa, filepath.Join(dir, filepath.FromSlash(tt.changed)))
			assertEqual(t, "tests selected for "+tt.changed, sortedIDs(selected), sortedIDs(want))
		})
	}
}

// Without the last file of a pattern, the code doesn't compile.
func TestLoad_EmbedPatternWithoutFiles(t *testing.T) {
	t.Parallel()
	dir := copyPlayground(t, nil)
	if err := os.Remove(filepath.Join(dir, "store", "seed.sql")); err != nil {
		t.Fatal(err)
	}
	fa := NewFileAnalyzer(playgroundPkg, nil, WithModuleDir(dir))
	if err := fa.Load(); err == nil || !strings.Contains(err.Error(), "seed.sql") {
		t.Errorf("Load() = %v, want an error about seed.sql", err)
	}
}

func TestDetermineTests_InputPaths(t *testing.T) {
	t.Parallel()
	shipping := []string{playgroundPkg + "/shipping.TestCost", playgroundPkg + "/shipping.TestFree"}
	all := len(allTests(t))

	t.Run("symlink", func(t *testing.T) {
		t.Parallel()
		dir := copyPlayground(t, nil)
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(dir, link); err != nil {
			t.Skip(err)
		}
		// The usual configuration, "^<<basepath>>/config.yaml$", contains the path as the user sees it.
		usage := WithMiscUsages(MiscUsage{
			Regexp: regexp.MustCompile("^" + regexp.QuoteMeta(filepath.Join(link, "config.yaml")) + "$"),
			UsedBy: []MiscUser{{PkgPath: playgroundPkg + "/shipping", All: true}},
		})
		for _, moduleDir := range []string{dir, link} {
			fa := loadShop(t, moduleDir, usage)
			for _, base := range []string{dir, link} {
				selected := selectPaths(fa, filepath.Join(base, "shipping", "cost.go"))
				assertEqual(t, "tests selected for "+base+" in "+moduleDir, sortedIDs(selected), shipping)
			}
			selected := selectPaths(fa, filepath.Join(link, "config.yaml"))
			assertEqual(t, "tests selected by miscUsages in "+moduleDir, sortedIDs(selected), shipping)
		}
	})

	t.Run("Go file that is a symlink", func(t *testing.T) {
		t.Parallel()
		dir := copyPlayground(t, map[string]string{"shared/linked.txt": "package shipping\n\nfunc init() {}\n"})
		if err := os.Symlink(filepath.Join(dir, "shared", "linked.txt"), filepath.Join(dir, "shipping", "linked.go")); err != nil {
			t.Skip(err)
		}
		fa := loadShop(t, dir)
		for _, file := range []string{"shipping/linked.go", "shared/linked.txt"} {
			selected := selectPaths(fa, filepath.Join(dir, filepath.FromSlash(file)))
			assertEqual(t, "tests selected for "+file, sortedIDs(selected), shipping)
		}
	})

	t.Run("relative path", func(t *testing.T) {
		t.Parallel()
		selected := selectPaths(loadPlayground(t), filepath.Join("testdata", "playground", "shipping", "cost.go"))
		assertEqual(t, "tests selected", sortedIDs(selected), shipping)
	})

	// git lists a changed submodule as a folder.
	t.Run("folder", func(t *testing.T) {
		t.Parallel()
		if got := len(selectFiles(t, loadPlayground(t), "native")); got != all {
			t.Errorf("a folder selects %d tests, want all %d", got, all)
		}
	})

	t.Run("module without tests", func(t *testing.T) {
		t.Parallel()
		dir := writeModule(t, map[string]string{"m.go": "package m\n"})
		fa := NewFileAnalyzer(tempPkg, []string{filepath.Join(dir, "go.mod")}, WithModuleDir(dir))
		if err := fa.Load(); err != nil {
			t.Fatal(err)
		}
		if testedPkgs, count := fa.DetermineTests(); len(testedPkgs) != 0 || count != 0 {
			t.Errorf("DetermineTests() = %v, %d, want nothing", testedPkgs, count)
		}
	})
}

func TestNotes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		options []Option
		changed []string
		want    []string
	}{
		{name: "nothing to say", changed: []string{"shipping/cost.go"}, want: []string{}},
		{
			name:    "depth limit",
			options: []Option{WithDepth(10)},
			changed: []string{"shipping/cost.go"},
			want:    []string{"depth is limited to 10, so affected tests can be missed"},
		},
		{
			// After a package was renamed, for example.
			name: "miscUsages that finds nothing",
			options: []Option{WithMiscUsages(MiscUsage{
				Regexp: regexp.MustCompile(`config\.yaml$`),
				UsedBy: []MiscUser{{PkgPath: playgroundPkg + "/renamed", All: true}, {PkgPath: playgroundPkg + "/money", All: true}},
			})},
			changed: []string{"config.yaml"},
			want:    []string{"miscUsages says that config.yaml is used by example.com/shop/renamed, but finds nothing there"},
		},
		{name: "known file", changed: []string{"go.mod"}, want: []string{"everything selected: go.mod changed"}},
		{
			name:    "unknown file",
			changed: []string{"config.yaml"},
			want: []string{
				`everything selected: config.yaml changed. If it can't affect tests, add it to "ignore". If it affects some, use "miscUsages".`,
			},
		},
		{
			name:    "many files",
			changed: []string{"go.mod", "e", "d", "c", "b", "a"},
			want: []string{
				`everything selected: a changed. If it can't affect tests, add it to "ignore". If it affects some, use "miscUsages".`,
				`everything selected: b changed. If it can't affect tests, add it to "ignore". If it affects some, use "miscUsages".`,
				`everything selected: c changed. If it can't affect tests, add it to "ignore". If it affects some, use "miscUsages".`,
				"3 more reasons to select everything",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var paths []string
			for _, path := range tt.changed {
				paths = append(paths, playgroundPath(t, path))
			}
			fa := sharedPlayground(t, paths, tt.options...)
			fa.DetermineTests()
			assertEqual(t, "notes", fa.Notes(), tt.want)
		})
	}
}
