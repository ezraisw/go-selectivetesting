package selectivetesting_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	selectivetesting "github.com/ezraisw/go-selectivetesting"
)

const demoPkg = "example.com/demo"

func demoPath(t *testing.T, elems ...string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join(append([]string{"testdata", "demo"}, elems...)...))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// loadDemo loads the demo module. It can only be called once per test, because it makes the test run in parallel.
func loadDemo(t *testing.T, changed string, options ...selectivetesting.Option) *selectivetesting.FileAnalyzer {
	t.Helper()
	t.Parallel()
	options = append([]selectivetesting.Option{selectivetesting.WithModuleDir(demoPath(t))}, options...)
	fa := selectivetesting.NewFileAnalyzer(demoPkg, []string{demoPath(t, changed)}, options...)
	if err := fa.Load(); err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	return fa
}

// selectTests returns the selected test names, keyed by package path relative to the demo module.
func selectTests(t *testing.T, changed string, options ...selectivetesting.Option) map[string][]string {
	t.Helper()
	testedPkgs, _ := loadDemo(t, changed, options...).DetermineTests()
	got := make(map[string][]string, len(testedPkgs))
	for pkgPath, testedPkg := range testedPkgs {
		names := testedPkg.Names.ToSlice()
		sort.Strings(names)
		got[strings.TrimPrefix(strings.TrimPrefix(pkgPath, demoPkg), "/")] = names
	}
	return got
}

func assertSelected(t *testing.T, got, want map[string][]string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("selected tests:\n got %v\nwant %v", got, want)
	}
}

func TestDetermineTests_Depth(t *testing.T) {
	patterns := selectivetesting.WithPatterns("./chain", "./chainext")
	everything := map[string][]string{
		"chain":    {"TestLeaf", "TestMid", "TestTop"},
		"chainext": {"TestUseLeaf"},
	}

	tests := []struct {
		name    string
		options []selectivetesting.Option
		want    map[string][]string
	}{
		{
			name:    "one step reaches direct users only",
			options: []selectivetesting.Option{selectivetesting.WithDepth(1)},
			want:    map[string][]string{"chain": {"TestLeaf"}},
		},
		{
			name:    "two steps cross into other packages",
			options: []selectivetesting.Option{selectivetesting.WithDepth(2)},
			want: map[string][]string{
				"chain":    {"TestLeaf", "TestMid"},
				"chainext": {"TestUseLeaf"},
			},
		},
		{
			name:    "three steps reach the whole chain",
			options: []selectivetesting.Option{selectivetesting.WithDepth(3)},
			want:    everything,
		},
		{
			name: "default is unlimited",
			want: everything,
		},
		{
			name:    "zero is unlimited",
			options: []selectivetesting.Option{selectivetesting.WithDepth(0)},
			want:    everything,
		},
		{
			name:    "negative is unlimited",
			options: []selectivetesting.Option{selectivetesting.WithDepth(-1)},
			want:    everything,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := append([]selectivetesting.Option{patterns}, tt.options...)
			assertSelected(t, selectTests(t, "chain/leaf.go", options...), tt.want)
		})
	}
}

// chain matches no pattern, so none of its own tests are selected.
func TestDetermineTests_DependencyOutsidePatterns(t *testing.T) {
	got := selectTests(t, "chain/leaf.go", selectivetesting.WithPatterns("./chainext"))
	assertSelected(t, got, map[string][]string{"chainext": {"TestUseLeaf"}})
}

func TestDetermineTests_ChangedTestFileSelectsWholePackage(t *testing.T) {
	got := selectTests(t, "chain/chain_test.go")
	assertSelected(t, got, map[string][]string{"chain": {"*"}})
}

func TestDetermineTests_CountAndNotable(t *testing.T) {
	fa := loadDemo(t, "chain/leaf.go",
		selectivetesting.WithPatterns("./chain", "./chainext"),
		selectivetesting.WithDepth(3),
	)
	testedPkgs, count := fa.DetermineTests()

	if count != 4 {
		t.Errorf("unique test count = %d, want 4", count)
	}
	if !testedPkgs[demoPkg+"/chain"].HasNotable {
		t.Error("chain contains the changed file, want HasNotable = true")
	}
	if testedPkgs[demoPkg+"/chainext"].HasNotable {
		t.Error("chainext contains no changed file, want HasNotable = false")
	}
}

func TestDetermineTests_TestAll(t *testing.T) {
	got := selectTests(t, "chain/leaf.go",
		selectivetesting.WithPatterns("./chain", "./iface"),
		selectivetesting.WithTestAll(true),
	)
	assertSelected(t, got, map[string][]string{"chain": {"*"}, "iface": {"*"}})
}

// A value whose inferred type is an alias must count as a direct use of the aliased type.
func TestDetermineTests_InferredAlias(t *testing.T) {
	got := selectTests(t, "aliased/target.go", selectivetesting.WithPatterns("./aliased"), selectivetesting.WithDepth(1))
	assertSelected(t, got, map[string][]string{"aliased": {"TestInferredAlias"}})
}

func TestDetermineTests_MiscUsages(t *testing.T) {
	assetsPkg := demoPkg + "/assets"

	tests := []struct {
		name     string
		regexp   string
		user     selectivetesting.MiscUser
		patterns []string
		want     map[string][]string
	}{
		{
			name:   "object names",
			regexp: `\.sql$`,
			user:   selectivetesting.MiscUser{PkgPath: assetsPkg, ObjNames: []string{"Query"}},
			want:   map[string][]string{"assets": {"TestQuery"}},
		},
		{
			name:   "file names",
			regexp: `\.sql$`,
			user:   selectivetesting.MiscUser{PkgPath: assetsPkg, FileNames: []string{"more.go"}},
			want:   map[string][]string{"assets": {"TestMore"}},
		},
		{
			name:   "whole package",
			regexp: `\.sql$`,
			user:   selectivetesting.MiscUser{PkgPath: assetsPkg, All: true},
			want:   map[string][]string{"assets": {"*"}},
		},
		{
			name:   "recursive",
			regexp: `\.sql$`,
			user:   selectivetesting.MiscUser{PkgPath: assetsPkg + "/...", All: true},
			want:   map[string][]string{"assets": {"*"}, "assets/sub": {"*"}}, // Not the sibling assetsextra.
		},
		{
			name:     "pattern does not match, so no rule knows the file",
			regexp:   `\.json$`,
			user:     selectivetesting.MiscUser{PkgPath: assetsPkg, ObjNames: []string{"Query"}},
			patterns: []string{"./assets"},
			want:     map[string][]string{"assets": {"*"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := []selectivetesting.Option{selectivetesting.WithMiscUsages(selectivetesting.MiscUsage{
				Regexp: regexp.MustCompile(tt.regexp),
				UsedBy: []selectivetesting.MiscUser{tt.user},
			})}
			if tt.patterns != nil {
				options = append(options, selectivetesting.WithPatterns(tt.patterns...))
			}
			assertSelected(t, selectTests(t, "assets/query.sql", options...), tt.want)
		})
	}
}

func TestDetermineTests_InterfaceImplementation(t *testing.T) {
	tests := []struct {
		name, changed string
		depth         int
		want          map[string][]string
	}{
		{
			name:    "reached through the type",
			changed: "iface/impl.go",
			depth:   3,
			want:    map[string][]string{"iface": {"*"}},
		},
		{
			name:    "a mock does not count",
			changed: "portimpl/save.go",
			depth:   10,
			want:    map[string][]string{"service": {"TestHandle"}}, // Not mocked.TestMocked.
		},
		{
			name:    "promoted method called from another package",
			changed: "portimpl/save.go",
			depth:   3,
			want:    map[string][]string{"service": {"TestHandle"}},
		},
		{
			name:    "same method name but different signature",
			changed: "portimpl/decoy.go",
			depth:   10,
			want:    map[string][]string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertSelected(t, selectTests(t, tt.changed, selectivetesting.WithDepth(tt.depth)), tt.want)
		})
	}
}

// An unexported method can only be called without a visible usage through an interface of its own package.
func TestDetermineTests_UnexportedMethod(t *testing.T) {
	tests := []struct {
		name, changed string
		want          map[string][]string
	}{
		{"no interface has it", "hidden/plain.go", map[string][]string{}},
		{"an interface has it", "hidden/iface.go", map[string][]string{"hidden": {"TestIface", "TestType"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := selectTests(t, tt.changed, selectivetesting.WithPatterns("./hidden"), selectivetesting.WithDepth(10))
			assertSelected(t, got, tt.want)
		})
	}
}

func TestDetermineTests_SuiteMethodSelectsRunner(t *testing.T) {
	tests := []struct {
		name, changed string
		chainTests    []string
	}{
		{"test method", "chain/leaf.go", []string{"TestLeaf", "TestMid", "TestTop"}},
		{"setup method", "chain/other.go", []string{"TestOther"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := selectTests(t, tt.changed, selectivetesting.WithPatterns("./chain", "./suite"))
			assertSelected(t, got, map[string][]string{"chain": tt.chainTests, "suite": {"TestRunner"}})
		})
	}
}

func TestDetermineTests_GenericMethod(t *testing.T) {
	got := selectTests(t, "generic/get.go", selectivetesting.WithPatterns("./generic"), selectivetesting.WithDepth(1))
	assertSelected(t, got, map[string][]string{"generic": {"TestGet"}})
}

func TestDetermineTests_HelperInExternalTestsOfRootPackage(t *testing.T) {
	got := selectTests(t, "demo.go", selectivetesting.WithPatterns("."), selectivetesting.WithDepth(2))
	assertSelected(t, got, map[string][]string{"": {"TestThroughHelper"}})
}

func TestDetermineTests_TestMainSelectsWholePackage(t *testing.T) {
	fa := loadDemo(t, "mainsetup/setup.go", selectivetesting.WithPatterns("./mainsetup"))
	testedPkgs, count := fa.DetermineTests()

	if count != 2 {
		t.Errorf("unique test count = %d, want 2", count)
	}
	testedPkg := testedPkgs[demoPkg+"/mainsetup"]
	if testedPkg == nil || !testedPkg.Names.Has("*") {
		t.Errorf("selected %+v, want every test in mainsetup", testedPkg)
	}
}

// The linker can connect go:linkname with any package, so everything is selected.
func TestDetermineTests_Linkname(t *testing.T) {
	everything := map[string][]string{"chain": {"*"}, "linked/b": {"*"}}
	for changed, want := range map[string]map[string][]string{
		"linked/a/secret.go": everything,
		"linked/a/hidden.go": everything,
		"linked/a/plain.go":  {},
	} {
		t.Run(changed, func(t *testing.T) {
			got := selectTests(t, changed, selectivetesting.WithPatterns("./linked/...", "./chain"))
			assertSelected(t, got, want)
		})
	}
}

func TestLoad_ReportsCompileErrors(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module example.com/broken\n\ngo 1.21\n")
	writeFile(t, filepath.Join(dir, "broken.go"), "package broken\n\nfunc Broken() { undefined() }\n")

	fa := selectivetesting.NewFileAnalyzer("example.com/broken", nil, selectivetesting.WithModuleDir(dir))
	if err := fa.Load(); err == nil {
		t.Error("Load() succeeded on code that does not compile, want an error")
	}
}

func TestMarshalJSON_ReportsUsages(t *testing.T) {
	data, err := json.Marshal(loadDemo(t, "chain/leaf.go", selectivetesting.WithPatterns("./chain")))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Definitions map[string]struct {
			File   string   `json:"file"`
			UsedBy []string `json:"usedBy"`
		} `json:"definitions"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}

	leaf := out.Definitions["example.com/demo/chain.Leaf (leaf.go:3)"]
	if want := demoPath(t, "chain", "leaf.go"); leaf.File != want {
		t.Errorf("Leaf file = %q, want %q", leaf.File, want)
	}
	want := []string{
		"example.com/demo/chain.Mid (mid.go:3)",
		"example.com/demo/chain.TestLeaf (chain_test.go:5)",
	}
	if !reflect.DeepEqual(leaf.UsedBy, want) {
		t.Errorf("Leaf usedBy = %v, want %v", leaf.UsedBy, want)
	}
}
