package selectivetesting

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ezraisw/go-selectivetesting/internal/changes"
)

// TestMeasure shows how fast and how accurate the selection is on a real module. It checks nothing.
//
//	SELECTIVETESTING_MEASURE_DIR=/path/to/module go test -run TestMeasure -v .
func TestMeasure(t *testing.T) {
	dir := os.Getenv("SELECTIVETESTING_MEASURE_DIR")
	if dir == "" {
		t.Skip("SELECTIVETESTING_MEASURE_DIR is not set")
	}
	cmd := exec.Command("go", "list", "-m")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	module, _, _ := strings.Cut(string(out), "\n")

	fa := NewFileAnalyzer(module, nil, WithModuleDir(dir))
	for round := 1; round <= 3; round++ {
		start := time.Now()
		l, err := fa.load()
		if err != nil {
			t.Fatal(err)
		}
		loading := time.Since(start)
		fa.setLoaded(l)
		total := time.Since(start)
		fmt.Printf("round %d: loading %.2fs, graph %.2fs, total %.2fs\n", round, loading.Seconds(), (total - loading).Seconds(), total.Seconds())
	}

	tests := 0
	for _, names := range fa.testNames {
		tests += names.Len()
	}
	share := func(im impact) float64 { return 100 * float64(len(fa.follow(im))) / float64(tests) }

	unique := make(map[string]struct{})
	for _, pkg := range fa.loaded.roots {
		for _, file := range pkg.GoFiles {
			if !strings.HasSuffix(file, "_test.go") {
				unique[file] = struct{}{}
			}
		}
	}
	files := make([]string, 0, len(unique))
	for file := range unique {
		files = append(files, file)
	}
	sort.Strings(files)

	var perFile, perDecl []float64
	for i := 0; i < len(files); i += 4 {
		perFile = append(perFile, share(fa.classify(changes.FromList(files[i:i+1]))))

		// The average of a file, so that long files don't count more than short ones.
		sum, decls := 0.0, fa.graph.declsIn(files[i])
		for _, d := range decls {
			sum += share(impact{decls: []*decl{d}})
		}
		perDecl = append(perDecl, sum/float64(max(len(decls), 1)))
	}
	fmt.Printf("%d tests, %d of %d files\n", tests, len(perFile), len(files))
	printShares("one file changed", perFile)
	printShares("one declaration changed", perDecl)
}

func printShares(name string, shares []float64) {
	sort.Float64s(shares)
	sum := 0.0
	for _, share := range shares {
		sum += share
	}
	n := len(shares)
	fmt.Printf("%s: average %.1f%%, median %.1f%%, 90th percentile %.1f%% of the tests\n", name, sum/float64(n), shares[n/2], shares[n*9/10])
}
