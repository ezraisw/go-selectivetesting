package selectivetesting

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ezraisw/go-selectivetesting/internal/changes"
	"github.com/ezraisw/go-selectivetesting/internal/gittest"
	"github.com/ezraisw/go-selectivetesting/internal/util"
	"golang.org/x/tools/txtar"
)

const (
	playgroundPkg   = "example.com/shop"
	knownMissesFile = "known_misses.txt"
)

// playgroundModules are the folders of the modules in the playground, by module path.
var playgroundModules = map[string]string{
	playgroundPkg:             "",
	"example.com/shopplugins": "plugins/",
	"example.com/rates":       "rates/",
}

var update = flag.Bool("update", false, "rewrite known_misses.txt of the playground")

func playgroundPath(t *testing.T, elems ...string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join(append([]string{"testdata", "playground"}, elems...)...))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func newPlayground(dir string) (*FileAnalyzer, error) {
	fa := NewFileAnalyzer(playgroundPkg, nil, WithModuleDir(dir))
	return fa, fa.Load()
}

var (
	playgroundOnce sync.Once
	playgroundFA   *FileAnalyzer
	playgroundErr  error
)

// loadPlayground returns an analyzer with default options, loaded once per test run.
func loadPlayground(t *testing.T) *FileAnalyzer {
	t.Helper()
	dir := playgroundPath(t)
	playgroundOnce.Do(func() { playgroundFA, playgroundErr = newPlayground(dir) })
	if playgroundErr != nil {
		t.Fatalf("loading the playground: %v", playgroundErr)
	}
	return playgroundFA
}

// selectFiles returns the tests selected for changed files, given relative to the playground.
func selectFiles(t *testing.T, fa *FileAnalyzer, paths ...string) map[testID]struct{} {
	t.Helper()
	absPaths := make([]string, 0, len(paths))
	for _, path := range paths {
		absPaths = append(absPaths, playgroundPath(t, filepath.FromSlash(path)))
	}
	return selectPaths(fa, absPaths...)
}

// selectPaths returns the tests selected for changed files, given by absolute path.
func selectPaths(fa *FileAnalyzer, paths ...string) map[testID]struct{} {
	return fa.follow(fa.classify(changes.FromList(paths)))
}

// goInPlayground runs a go command in the playground and returns its standard output.
func goInPlayground(t *testing.T, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = playgroundPath(t)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, exitErr.Stderr)
		}
		t.Fatalf("go %s: %v", strings.Join(args, " "), err)
	}
	return out
}

// allTests returns everything that go test runs in the playground by default.
func allTests(t *testing.T) map[testID]struct{} {
	t.Helper()
	all := make(map[testID]struct{})
	var names []string
	scanner := bufio.NewScanner(bytes.NewReader(goInPlayground(t, "test", "-list", ".", "./...")))
	for scanner.Scan() {
		// The names of a package come before its "ok" line.
		fields := strings.Fields(scanner.Text())
		switch {
		case len(fields) >= 2 && fields[0] == "ok":
			for _, name := range names {
				all[testID{fields[1], name}] = struct{}{}
			}
			names = nil
		case len(fields) == 1 && !strings.HasPrefix(fields[0], "Benchmark"):
			names = append(names, fields[0])
		}
	}
	if len(all) == 0 {
		t.Fatal("go test -list found no tests in the playground")
	}
	return all
}

type expectation struct {
	change               string
	must, mustNot        map[testID]struct{}
	knownMiss, noneAtAll bool
}

var codeSpan = regexp.MustCompile("`([^`]+)`")

// parseCell returns the tests that a cell of the table stands for.
func parseCell(t *testing.T, cell string, all map[testID]struct{}) map[testID]struct{} {
	t.Helper()
	tests := make(map[testID]struct{})
	for _, match := range codeSpan.FindAllStringSubmatch(cell, -1) {
		pkg, name := match[1], ""
		if i := strings.LastIndex(pkg, "."); i >= 0 {
			pkg, name = pkg[:i], pkg[i+1:]
		}
		pkgPath := playgroundPkg + "/" + pkg
		if pkg == "shop" {
			pkgPath = playgroundPkg
		}

		found := false
		for id := range all {
			if match[1] == "*" || id.pkg == pkgPath && (name == "" || id.name == name) {
				tests[id] = struct{}{}
				found = true
			}
		}
		if !found {
			t.Errorf("%s in the table names no test", match[0])
		}
	}
	return tests
}

// runsHere reports whether the package of a changed file is built on this platform.
func runsHere(t *testing.T, change string) bool {
	t.Helper()
	switch {
	case strings.HasPrefix(change, "native/c/"):
		return strings.TrimSpace(string(goInPlayground(t, "env", "CGO_ENABLED"))) == "1"
	case strings.HasPrefix(change, "native/asm/"):
		return runtime.GOARCH == "amd64"
	}
	return true
}

// The sections of EXPECTATIONS.md that have a table.
const (
	fileTable = "When a file changes"
	editTable = "When comparing versions"
)

// expectations reads the table in a section of EXPECTATIONS.md, without the rows that don't apply to this platform.
func expectations(t *testing.T, section string, all map[testID]struct{}) []expectation {
	t.Helper()
	data, err := os.ReadFile(playgroundPath(t, "EXPECTATIONS.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, text, _ := strings.Cut(string(data), "\n## "+section+"\n")
	text, _, _ = strings.Cut(text, "\n## ")

	var rows []expectation
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "| "), "|")
		// An empty last cell would be trimmed away, but every row has a reason.
		if len(cells) != 5 {
			t.Fatalf("row has %d cells, want 5: %s", len(cells), line)
		}
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}

		row := expectation{change: strings.Trim(cells[0], "`"), noneAtAll: cells[1] == "nothing"}
		file := playgroundPath(t, row.change)
		if section == editTable {
			file = editPath(row.change)
		}
		if _, err := os.Stat(file); err != nil {
			t.Errorf("the table names a missing file: %v", err)
		}
		switch cells[3] {
		case "":
		case "known miss":
			row.knownMiss = true
		default:
			t.Errorf("%s: unknown status %q", row.change, cells[3])
		}
		if !runsHere(t, row.change) {
			continue
		}
		row.must, row.mustNot = parseCell(t, cells[1], all), parseCell(t, cells[2], all)
		if len(row.must) == 0 && !row.noneAtAll {
			t.Errorf("%s: the row selects no test, write \"nothing\" if that is meant", row.change)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		t.Fatalf("EXPECTATIONS.md has no table in the section %q", section)
	}
	return rows
}

// check compares the selected tests with a row of the table.
func (row expectation) check(t *testing.T, selected map[testID]struct{}) {
	t.Helper()
	missed := make(map[testID]struct{})
	for id := range row.must {
		if _, ok := selected[id]; !ok {
			missed[id] = struct{}{}
		}
	}
	switch {
	case row.knownMiss && len(missed) == 0:
		t.Errorf("remove the mark: %s", row.change)
	case !row.knownMiss && len(missed) > 0:
		t.Errorf("missed %v", sortedIDs(missed))
	}

	wrong := make(map[testID]struct{})
	for id := range row.mustNot {
		if _, ok := selected[id]; ok {
			wrong[id] = struct{}{}
		}
	}
	if len(wrong) > 0 {
		t.Errorf("selected without need: %v", sortedIDs(wrong))
	}
}

func sortedIDs(ids map[testID]struct{}) []string {
	names := make([]string, 0, len(ids))
	for id := range ids {
		names = append(names, id.String())
	}
	sort.Strings(names)
	return names
}

func TestPlayground_Table(t *testing.T) {
	t.Parallel()
	fa := loadPlayground(t)
	for _, row := range expectations(t, fileTable, allTests(t)) {
		t.Run(row.change, func(t *testing.T) { row.check(t, selectFiles(t, fa, row.change)) })
	}
}

func editPath(name string) string { return filepath.Join("testdata", "edits", name+".txtar") }

// editNames returns the names of the edits in testdata/edits.
func editNames(t *testing.T) []string {
	t.Helper()
	names, err := filepath.Glob(editPath("*"))
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range names {
		names[i] = strings.TrimSuffix(filepath.Base(name), ".txtar")
	}
	return names
}

// applyEdit makes an edit of testdata/edits in a copy of the playground, and returns the changed files.
func applyEdit(t *testing.T, dir, name string) []changes.File {
	t.Helper()
	archive, err := txtar.ParseFile(editPath(name))
	if err != nil {
		t.Fatal(err)
	}
	var changed []changes.File
	for _, file := range archive.Files {
		changed = append(changed, writeChange(t, dir, file.Name, file.Data))
	}
	return changed
}

// TestPlayground_Edits checks each edit of the second table, once with git and once as a diff.
func TestPlayground_Edits(t *testing.T) {
	t.Parallel()
	rows := expectations(t, editTable, allTests(t))
	var named []string
	for _, row := range rows {
		named = append(named, row.change)
		t.Run(row.change, func(t *testing.T) {
			t.Parallel()
			r := gittest.New(t, nil)
			if err := os.CopyFS(r.Dir, os.DirFS(playgroundPath(t))); err != nil {
				t.Fatal(err)
			}
			r.Commit("shop")
			applyEdit(t, r.Dir, row.change)

			check := func(source Option) {
				t.Helper()
				fa := NewFileAnalyzer(playgroundPkg, nil, WithModuleDir(r.Dir), source)
				if err := fa.Load(); err != nil {
					t.Fatal(err)
				}
				row.check(t, fa.follow(fa.classify(fa.changed)))
				assertEqual(t, "notes", append([]string{}, fa.Notes()...), []string{})
			}
			check(WithSince("HEAD"))
			r.Git("add", "-A") // A diff has no untracked files.
			check(WithDiff(r.Diff("HEAD"), r.Dir))
		})
	}
	sort.Strings(named)
	assertEqual(t, "edits in the table", named, editNames(t))
}

// TestPlayground_Comparison checks that comparing finds a changed function. It has to select the same as following that
// function alone.
func TestPlayground_Comparison(t *testing.T) {
	t.Parallel()
	fa := loadPlayground(t)
	functions := 0
	for file := range fa.index.files {
		if filepath.Ext(file) != ".go" {
			continue
		}
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, file, content, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, node := range parsed.Decls {
			fn, ok := node.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			d := fa.graph.declAtLine(file, fset.Position(fn.Pos()).Line)
			if d == nil {
				continue // Its package isn't in the graph.
			}
			functions++
			body := fset.Position(fn.Body.Lbrace).Offset + 1
			old := string(content[:body]) + " _ = 0;" + string(content[body:])
			selected := sortedIDs(fa.follow(fa.classify([]changes.File{{Path: file, Old: []byte(old), Origin: changes.Compared}})))
			assertEqual(t, fa.relativePath(file)+": "+d.name, selected, sortedIDs(fa.follow(impact{decls: []*decl{d}})))
		}
	}
	if functions < 50 {
		t.Errorf("compared only %d functions", functions)
	}
}

// coveredBlock is the start of a piece of code, in a file relative to the playground.
type coveredBlock struct {
	file string
	line int
}

// coverage runs every test of the playground alone, and returns the tests that ran each piece of code.
func coverage(t *testing.T, all map[testID]struct{}) map[coveredBlock]map[testID]struct{} {
	t.Helper()
	testsOf := make(map[string][]string)
	for id := range all {
		testsOf[id.pkg] = append(testsOf[id.pkg], id.name)
	}

	var (
		wg       sync.WaitGroup
		mut      sync.Mutex
		failures []string
		tmp      = t.TempDir()
		slots    = make(chan struct{}, runtime.GOMAXPROCS(0))
		covered  = make(map[coveredBlock]map[testID]struct{})
	)
	run := func(dir, name string, args ...string) error {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, out)
		}
		return nil
	}
	n := 0
	for pkg, names := range testsOf {
		n++
		prefix := filepath.Join(tmp, strconv.Itoa(n))
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()

			fail := func(err error) {
				mut.Lock()
				defer mut.Unlock()
				failures = append(failures, err.Error())
			}
			binary := prefix + ".test"
			if err := run(playgroundPath(t), "go", "test", "-c", "-cover", "-coverpkg=./...,example.com/shopplugins/...,example.com/rates/...", "-o", binary, pkg); err != nil {
				fail(err)
				return
			}
			for _, name := range names {
				profile := prefix + "." + name + ".out"
				dir := playgroundPath(t, strings.TrimPrefix(strings.TrimPrefix(pkg, playgroundPkg), "/"))
				if err := run(dir, binary, "-test.run", "^"+name+"$", "-test.coverprofile", profile); err != nil {
					fail(err)
					continue
				}
				blocks, err := readProfile(profile)
				if err != nil {
					fail(err)
					continue
				}
				mut.Lock()
				for _, block := range blocks {
					util.MapGetOrCreate(covered, block, func() map[testID]struct{} { return make(map[testID]struct{}) })[testID{pkg, name}] = struct{}{}
				}
				mut.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(failures) > 0 {
		t.Fatal(strings.Join(failures, "\n"))
	}
	return covered
}

// readProfile returns the blocks that ran at least once, from lines such as "example.com/shop/money/amount.go:5.39,5.71 1 1".
func readProfile(path string) ([]coveredBlock, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var blocks []coveredBlock
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" || strings.HasPrefix(line, "mode:") || strings.HasSuffix(line, " 0") {
			continue
		}
		file, position, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("unexpected line in %s: %s", path, line)
		}
		start, err := strconv.Atoi(position[:strings.Index(position, ".")])
		if err != nil {
			return nil, fmt.Errorf("unexpected line in %s: %s", path, line)
		}
		found := false
		for module, dir := range playgroundModules {
			if rest, ok := strings.CutPrefix(file, module+"/"); ok {
				blocks = append(blocks, coveredBlock{dir + rest, start})
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("%s belongs to no module of the playground", file)
		}
	}
	return blocks, nil
}

// TestPlayground_Coverage checks the minimum. A test that runs a changed declaration must be selected.
func TestPlayground_Coverage(t *testing.T) {
	t.Parallel()
	fa := loadPlayground(t)

	missed := make(map[string]struct{})
	for block, tests := range coverage(t, allTests(t)) {
		var (
			changed  string
			selected map[testID]struct{}
		)
		if d := fa.graph.declAtLine(playgroundPath(t, filepath.FromSlash(block.file)), block.line); d != nil {
			changed = block.file + ":" + d.name
			// A file can declare several init functions.
			n := 1
			for _, other := range fa.graph.declsIn(d.id.file) {
				if other.name == d.name && other.id.line < d.id.line {
					n++
				}
			}
			if n > 1 {
				changed += fmt.Sprintf("#%d", n)
			}
			selected = fa.follow(impact{decls: []*decl{d}})
		} else {
			// The graph leaves out modules that don't use the shop.
			changed = block.file
			selected = selectFiles(t, fa, block.file)
		}
		for id := range tests {
			if _, ok := selected[id]; !ok {
				missed[fmt.Sprintf("%s -> %s", changed, id)] = struct{}{}
			}
		}
	}
	compareKnownMisses(t, missed)
}

func compareKnownMisses(t *testing.T, missed map[string]struct{}) {
	t.Helper()
	path := playgroundPath(t, knownMissesFile)
	if *update {
		lines := make([]string, 0, len(missed))
		for line := range missed {
			lines = append(lines, line+"\n")
		}
		sort.Strings(lines)
		if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	known := make(map[string]struct{})
	for _, line := range strings.Split(string(data), "\n") {
		// Other platforms leave out some packages.
		if line != "" && runsHere(t, line) {
			known[line] = struct{}{}
		}
	}
	for line := range missed {
		if _, ok := known[line]; !ok {
			t.Errorf("new miss: %s", line)
		}
	}
	for line := range known {
		if _, ok := missed[line]; !ok {
			t.Errorf("fixed, run with -update: %s", line)
		}
	}
}

type listedPackage struct {
	Dir, ImportPath   string
	GoFiles, CgoFiles []string
	Deps              []string
	Module            *struct{ Path string }
}

// TestPlayground_Imports checks the maximum. A test can only be affected if its test binary contains the changed package.
func TestPlayground_Imports(t *testing.T) {
	t.Parallel()
	fa := loadPlayground(t)

	packageOf := make(map[string]string)               // By file, relative to the playground.
	dependents := make(map[string]map[string]struct{}) // By import path, the tested packages.
	decoder := json.NewDecoder(bytes.NewReader(goInPlayground(t, "list", "-test", "-deps", "-json=Dir,ImportPath,GoFiles,CgoFiles,Deps,Module", "./...")))
	for {
		var pkg listedPackage
		if err := decoder.Decode(&pkg); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if pkg.Module == nil {
			continue // Standard library.
		}
		if tested, ok := strings.CutSuffix(pkg.ImportPath, ".test"); ok {
			for _, dep := range pkg.Deps {
				// A package that is built for one test only is listed as "path [tested.test]".
				dep, _, _ = strings.Cut(dep, " ")
				util.MapGetOrCreate(dependents, dep, func() map[string]struct{} { return make(map[string]struct{}) })[tested] = struct{}{}
			}
			continue
		}
		if strings.Contains(pkg.ImportPath, " ") {
			continue
		}
		for _, file := range append(pkg.GoFiles, pkg.CgoFiles...) {
			rel, err := filepath.Rel(playgroundPath(t), filepath.Join(pkg.Dir, file))
			if err != nil {
				t.Fatal(err)
			}
			packageOf[filepath.ToSlash(rel)] = pkg.ImportPath
		}
	}
	if len(packageOf) == 0 {
		t.Fatal("go list found no files in the playground")
	}

	check := func(changed, pkg string, selected map[testID]struct{}) {
		for id := range selected {
			if _, ok := dependents[pkg][id.pkg]; !ok {
				t.Errorf("%s selects %s, which does not depend on %s", changed, id, pkg)
			}
		}
	}
	for file, pkg := range packageOf {
		check(file, pkg, selectFiles(t, fa, file))
		for _, d := range fa.graph.declsIn(playgroundPath(t, filepath.FromSlash(file))) {
			check(file+":"+d.name, pkg, fa.follow(impact{decls: []*decl{d}}))
		}
	}
}

func TestPlayground_Repeatable(t *testing.T) {
	t.Parallel()
	dir := playgroundPath(t)
	rows := expectations(t, fileTable, allTests(t))

	results := make([]string, 5)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fa, err := newPlayground(dir)
			if err != nil {
				t.Errorf("loading the playground: %v", err)
				return
			}
			var result strings.Builder
			for _, row := range rows {
				fmt.Fprintln(&result, row.change, sortedIDs(selectFiles(t, fa, row.change)))
			}
			results[i] = result.String()
		}()
	}
	wg.Wait()
	for i, result := range results {
		if result != results[0] {
			t.Errorf("load %d selects something else:\n%s\nthan the first:\n%s", i+1, result, results[0])
		}
	}
}
