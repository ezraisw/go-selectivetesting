package selectivetesting

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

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
	testAll    bool

	// Set by Load.
	loaded    *loaded
	graph     *graph
	testNames map[string]util.Set[string] // The names of all tests, by tested package.
}

var defaultOptions = []Option{
	WithPatterns("./..."),
}

func NewFileAnalyzer(basePkg string, notableFileNames []string, options ...Option) *FileAnalyzer {
	fa := &FileAnalyzer{
		basePkg:          basePkg,
		notableFileNames: util.SetFrom(notableFileNames),
	}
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
	l, err := fa.load()
	if err != nil {
		return err
	}
	fa.setLoaded(l)
	return nil
}

func (fa *FileAnalyzer) setLoaded(l *loaded) {
	fa.loaded = l
	fa.graph = newGraph(l)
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

	im := fa.startingPoint(fa.notableFileNames.ToSlice())
	notablePkgs := util.NewSet[string]()
	for _, d := range im.decls {
		notablePkgs.Add(d.pkg)
	}

	tests := fa.follow(im)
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

// startingPoint returns what the changed files affect directly.
func (fa *FileAnalyzer) startingPoint(paths []string) impact {
	var im impact
	for _, path := range paths {
		im.decls = append(im.decls, fa.graph.declsIn(path)...)

		for _, miscUsage := range fa.miscUsages {
			if !miscUsage.Regexp.MatchString(path) {
				continue
			}
			for _, user := range miscUsage.UsedBy {
				im.decls = append(im.decls, fa.miscUserDecls(user)...)
			}
		}
	}
	return im
}

func (fa *FileAnalyzer) miscUserDecls(user MiscUser) []*decl {
	var decls []*decl

	// Is recursive?
	if strings.HasSuffix(user.PkgPath, "/...") {
		for pkgPath, pkgDecls := range fa.graph.pkgs {
			if util.MatchPkgPattern(user.PkgPath, pkgPath) {
				decls = append(decls, pkgDecls...)
			}
		}
		return decls
	}

	if user.All {
		return fa.graph.pkgs[user.PkgPath]
	}
	for _, fileName := range user.FileNames {
		decls = append(decls, fa.graph.declsIn(filepath.Join(fa.loaded.folder(user.PkgPath), fileName))...)
	}
	for _, objName := range user.ObjNames {
		decls = append(decls, fa.graph.named(user.PkgPath, objName)...)
	}
	return decls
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
