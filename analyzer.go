package selectivetesting

import (
	"encoding/json"
	"fmt"
	"go/build"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"sync"

	"github.com/ezraisw/go-selectivetesting/internal/changes"
	"github.com/ezraisw/go-selectivetesting/internal/util"
)

type MiscUser struct {
	PkgPath   string
	All       bool
	FileNames []string
	ObjNames  []string
}

type MiscUsage struct {
	Regexp *regexp.Regexp
	UsedBy []MiscUser
}

type TestedPackage struct {
	Names      util.Set[string]
	HasNotable bool
}

type FileAnalyzer struct {
	basePkg          string
	notableFileNames util.Set[string]

	moduleDir  string
	patterns   []string
	depth      int
	buildFlags []string
	miscUsages []MiscUsage
	ignore     []string
	testAll    bool
	since      *string // nil without WithSince.
	diff       *diffSource

	buildContext func() (*build.Context, error)  // See askBuildContext, which it asks once.
	moduleFolder func() (given, resolved string) // The folder of WithModuleDir, with and without symlinks.

	// Set by Load.
	changed   []changes.File
	always    impact // What Load adds to the impact of the changed files, see addNotComparable and checkDeletions.
	loaded    *loaded
	graph     *graph
	index     *fileIndex
	testNames map[string]util.Set[string] // The names of all tests, by tested package.

	// Set by DetermineTests.
	notes []string
}

var defaultOptions = []Option{
	WithPatterns("./..."),
}

func NewFileAnalyzer(basePkg string, notableFileNames []string, options ...Option) *FileAnalyzer {
	fa := &FileAnalyzer{
		basePkg:          basePkg,
		notableFileNames: util.SetFrom(notableFileNames),
	}
	fa.buildContext = sync.OnceValues(fa.askBuildContext)
	fa.moduleFolder = sync.OnceValues(func() (given, resolved string) {
		given, err := filepath.Abs(fa.moduleDir)
		if err != nil {
			given = fa.moduleDir
		}
		return given, resolveFolder(given)
	})
	fa.setLoaded(&loaded{})

	fa.applyOptions(defaultOptions)
	fa.applyOptions(options)

	return fa
}

func (fa *FileAnalyzer) applyOptions(options []Option) {
	for _, option := range options {
		option(fa)
	}
}

func (fa *FileAnalyzer) Load() error {
	repo, err := fa.findChanges()
	if err != nil {
		return err
	}
	if slices.ContainsFunc(fa.changed, func(file changes.File) bool { return file.Origin == changes.Compared }) {
		// Ask while the packages load. If it fails, classify gets the error.
		go func() { _, _ = fa.buildContext() }()
	}

	l, err := fa.load()
	if err != nil {
		return err
	}
	fa.setLoaded(l)
	switch {
	case repo != nil:
		fa.addNotComparable(repo)
	case fa.diff != nil && !fa.testAll:
		fa.checkDeletions()
	}
	return nil
}

func (fa *FileAnalyzer) setLoaded(l *loaded) {
	fa.loaded = l
	fa.graph = newGraph(l)
	fa.index = newFileIndex(l)
	fa.testNames = make(map[string]util.Set[string])
	for _, d := range fa.graph.decls {
		if d.test {
			util.MapGetOrCreate(fa.testNames, d.pkg, func() util.Set[string] { return util.NewSet[string]() }).Add(d.name)
		}
	}
}

func (fa *FileAnalyzer) DetermineTests() (map[string]*TestedPackage, int) {
	testedPkgs := make(map[string]*TestedPackage)
	if fa.testAll {
		for _, pkg := range fa.loaded.roots {
			testedPkgs[testedPackage(pkg)] = &TestedPackage{
				Names:      util.NewSet("*"),
				HasNotable: true,
			}
		}
		return testedPkgs, -1
	}

	im := fa.classify(fa.changed)
	im.dependents = append(im.dependents, fa.always.dependents...)
	im.everything = append(im.everything, fa.always.everything...)
	im.notes = append(im.notes, fa.always.notes...)
	notablePkgs := util.NewSet[string]()
	for _, d := range im.decls {
		notablePkgs.Add(d.pkg)
	}

	tests := fa.follow(im)
	fa.setNotes(im.notes, im.everything)
	for id := range tests {
		testedPkg := util.MapGetOrCreate(testedPkgs, id.pkg, func() *TestedPackage {
			return &TestedPackage{
				Names:      util.NewSet[string](),
				HasNotable: notablePkgs.Has(id.pkg),
			}
		})
		testedPkg.Names.Add(id.name)
	}

	// Consolidate test packages that test everything.
	for pkgPath, testedPkg := range testedPkgs {
		if testedPkg.Names.Len() == fa.testNames[pkgPath].Len() {
			testedPkg.Names = util.NewSet("*")
		}
	}

	return testedPkgs, len(tests)
}

// Notes returns what the user should know about the last call of DetermineTests, such as why everything was selected.
func (fa *FileAnalyzer) Notes() []string { return slices.Clone(fa.notes) }

func (fa *FileAnalyzer) setNotes(notes, everything []string) {
	const maxReasons = 3

	fa.notes = []string{}
	if fa.depth > 0 {
		fa.notes = append(fa.notes, fmt.Sprintf("depth is limited to %d, so affected tests can be missed", fa.depth))
	}
	fa.notes = append(fa.notes, slices.Compact(slices.Sorted(slices.Values(notes)))...)
	reasons := slices.Compact(slices.Sorted(slices.Values(everything)))
	for i, reason := range reasons {
		if i == maxReasons {
			fa.notes = append(fa.notes, fmt.Sprintf("%d more reasons to select everything", len(reasons)-maxReasons))
			break
		}
		fa.notes = append(fa.notes, "everything selected: "+reason)
	}
}

// MarshalJSON describes the graph, for debugging. Declarations are named by package, name and place, because the name
// alone is not unique.
func (fa *FileAnalyzer) MarshalJSON() ([]byte, error) {
	type jsonDefinition struct {
		File   string   `json:"file"`
		UsedBy []string `json:"usedBy"`
		Using  []string `json:"using"`
	}

	type jsonAnalyzer struct {
		TestFuncs   []string                  `json:"testFuncs"`
		Definitions map[string]jsonDefinition `json:"definitions"`
		FileObjs    map[string][]string       `json:"fileObjs"`
	}

	label := func(d *decl) string {
		return fmt.Sprintf("%s.%s (%s:%d)", d.pkg, d.name, filepath.Base(d.id.file), d.id.line)
	}
	labels := func(decls map[*decl]struct{}) []string {
		names := make([]string, 0, len(decls))
		for d := range decls {
			names = append(names, label(d))
		}
		sort.Strings(names)
		return names
	}

	x := jsonAnalyzer{
		TestFuncs:   make([]string, 0),
		Definitions: make(map[string]jsonDefinition, len(fa.graph.decls)),
		FileObjs:    make(map[string][]string, len(fa.graph.files)),
	}
	using := make(map[*decl]map[*decl]struct{}, len(fa.graph.decls))
	for _, d := range fa.graph.decls {
		if d.test {
			x.TestFuncs = append(x.TestFuncs, d.pkg+"."+d.name)
		}
		for user := range d.usedBy {
			util.MapGetOrCreate(using, user, func() map[*decl]struct{} { return make(map[*decl]struct{}) })[d] = struct{}{}
		}
	}
	sort.Strings(x.TestFuncs)

	for _, d := range fa.graph.decls {
		x.Definitions[label(d)] = jsonDefinition{
			File:   d.id.file,
			UsedBy: labels(d.usedBy),
			Using:  labels(using[d]),
		}
	}
	for file, decls := range fa.graph.files {
		names := make([]string, 0, len(decls))
		for _, d := range decls {
			names = append(names, label(d))
		}
		x.FileObjs[file] = names
	}

	return json.Marshal(x)
}
