package selectivetesting

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ezraisw/go-selectivetesting/internal/changes"
)

// knownByList are the edits in testdata/cases with tests that fail, but that a list of files doesn't select. The README
// has them as exceptions, because the new code doesn't show what is gone.
var knownByList = []string{"startup-code/deletedinit", "startup-code/stopsrunning"}

// knownByComparing are the edits with tests that fail, but that aren't selected even if both versions are compared.
var knownByComparing = []string{"compiler-errors/embedtype", "init-order/import"}

// TestCases_Real makes the edits in testdata/cases, testdata/compare and testdata/edits for real. Every test that passes
// before an edit and doesn't afterwards has to be selected.
//
//	SELECTIVETESTING_RUN_CASES=1 go test -run TestCases_Real -v .
func TestCases_Real(t *testing.T) {
	if os.Getenv("SELECTIVETESTING_RUN_CASES") == "" {
		t.Skip("SELECTIVETESTING_RUN_CASES is not set")
	}
	for folder, cases := range map[string]map[string]map[string][]string{"cases": changeCases, "compare": compareCases} {
		before := make(map[string]func() map[string]bool) // The tests that pass, by module.
		for name := range cases {
			before[name] = sync.OnceValue(func() map[string]bool { return applyCase(t, folder, name, "").passingTests(t) })
		}
		t.Run(folder, func(t *testing.T) {
			eachCase(t, folder, cases, func(t *testing.T, c changeCase, _ []string) {
				edit := strings.TrimPrefix(t.Name(), "TestCases_Real/"+folder+"/")
				name, _, _ := strings.Cut(edit, "/")
				missedByComparing, missedByList := c.missedTests(t, before[name]())
				if len(missedByComparing) > 0 != slices.Contains(knownByComparing, edit) {
					t.Errorf("comparing misses %v", missedByComparing)
				}
				// The edits in testdata/compare are mostly about removed code, which a list of files can't show.
				if folder == "cases" && len(missedByList) > 0 != slices.Contains(knownByList, edit) {
					t.Errorf("the list of files misses %v", missedByList)
				}
			})
		})
	}

	shop := func(t *testing.T) changeCase {
		return changeCase{dir: copyPlayground(t, nil), basePkg: playgroundPkg, patterns: []string{"./..."}}
	}
	before := sync.OnceValue(func() map[string]bool { return shop(t).passingTests(t) })
	t.Run("edits", func(t *testing.T) {
		for _, edit := range editNames(t) {
			t.Run(edit, func(t *testing.T) {
				t.Parallel()
				c := shop(t)
				c.changed = applyEdit(t, c.dir, edit)
				if missed, _ := c.missedTests(t, before()); len(missed) > 0 {
					t.Errorf("comparing misses %v", missed)
				}
			})
		}
	})
}

// missedTests returns the tests that fail because of the edit but aren't selected, if the old content of the changed files
// is known and if it isn't. It needs the tests that passed before the edit.
func (c changeCase) missedTests(t *testing.T, before map[string]bool) (byComparing, byList []string) {
	t.Helper()
	fa := c.load(t)
	everything := shortIDs(fa.follow(impact{everything: []string{"to see which tests there are"}}))
	after := c.passingTests(t)
	var failing []string
	for _, test := range everything {
		if before[test] && !after[test] {
			failing = append(failing, test)
		}
	}
	t.Logf("%d of %d tests fail: %v", len(failing), len(everything), failing)

	missed := func(files []changes.File) []string {
		selected := shortIDs(fa.follow(fa.classify(files)))
		return slices.DeleteFunc(slices.Clone(failing), func(test string) bool { return slices.Contains(selected, test) })
	}
	return missed(c.changed), missed(changes.FromList(c.paths()))
}

// passingTests runs the tests of the module as it is now, and returns those that pass, in the form of changeCases.
func (c changeCase) passingTests(t *testing.T) map[string]bool {
	patterns := c.patterns
	if slices.Equal(patterns, []string{"all"}) {
		patterns = []string{"./..."} // Without the tests of the standard library, which take minutes.
	}
	args := slices.Concat([]string{"test", "-vet=off", "-json"}, c.buildFlags, c.testArgs, patterns)
	cmd := exec.Command("go", args...)
	cmd.Dir = c.dir
	out, err := cmd.Output()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		t.Fatal(err)
	}

	passing := make(map[string]bool)
	for decoder := json.NewDecoder(bytes.NewReader(out)); ; {
		var event struct{ Action, Package, Test string }
		if err := decoder.Decode(&event); err == io.EOF {
			return passing
		} else if err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		if event.Action == "pass" && event.Test != "" && !strings.Contains(event.Test, "/") {
			passing[strings.TrimPrefix(event.Package, "example.com/")+"."+event.Test] = true
		}
	}
}
