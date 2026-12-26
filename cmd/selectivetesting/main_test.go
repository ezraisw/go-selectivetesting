package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const runMainEnv = "SELECTIVETESTING_RUN_MAIN"

// TestMain lets the test binary stand in for the CLI, so tests exercise real flags and exit codes.
func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// runCLI runs the CLI from inside the demo module. It can only be called once per test, because it makes the test run in
// parallel.
func runCLI(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	t.Parallel()
	return runCLIIn(t, filepath.Join("..", "..", "testdata", "demo"), "", args...)
}

// runCLIIn runs the CLI in a folder, with some input.
func runCLIIn(t *testing.T, dir, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var outBuf, errBuf bytes.Buffer
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), runMainEnv+"=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

type result struct {
	UniqueTestCount int `json:"uniqueTestCount"`
	Groups          []struct {
		Name       string `json:"name"`
		TestedPkgs []struct {
			PkgPath  string `json:"pkgPath"`
			RunRegex string `json:"runRegex"`
		} `json:"testedPkgs"`
	} `json:"groups"`
}

func runJSON(t *testing.T, args ...string) result {
	t.Helper()
	stdout, stderr, err := runCLI(t, args...)
	if err != nil {
		t.Fatalf("CLI failed: %v\n%s", err, stderr)
	}
	return parseResult(t, stdout)
}

func parseResult(t *testing.T, stdout string) result {
	t.Helper()
	var res result
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	return res
}

func (r result) runRegexes() map[string]string {
	regexes := make(map[string]string)
	for _, g := range r.Groups {
		for _, p := range g.TestedPkgs {
			regexes[g.Name+":"+p.PkgPath] = p.RunRegex
		}
	}
	return regexes
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCLI_Flags(t *testing.T) {
	res := runJSON(t, "-patterns=./chain, ./chainext", "-depth=2", "chain/leaf.go")

	if res.UniqueTestCount != 3 {
		t.Errorf("uniqueTestCount = %d, want 3", res.UniqueTestCount)
	}
	want := map[string]string{
		"default:example.com/demo/chain":    "^(TestLeaf|TestMid)$",
		"default:example.com/demo/chainext": "^TestUseLeaf$",
	}
	if got := res.runRegexes(); !reflect.DeepEqual(got, want) {
		t.Errorf("run regexes = %v, want %v", got, want)
	}
}

func TestCLI_FlagsOverrideConfigFile(t *testing.T) {
	cfgPath := writeConfig(t, `{
		"patterns": ["./chain"],
		"depth": 3,
		"groups": [{"name": "core", "patterns": ["example.com/demo/chain"]}]
	}`)
	res := runJSON(t, "-cfgpath="+cfgPath, "-depth=1", "chain/leaf.go")

	want := map[string]string{"core:example.com/demo/chain": "^TestLeaf$"}
	if got := res.runRegexes(); !reflect.DeepEqual(got, want) {
		t.Errorf("run regexes = %v, want %v", got, want)
	}
}

func TestCLI_MiscUsageBasePath(t *testing.T) {
	cfgPath := writeConfig(t, `{
		"patterns": ["./assets"],
		"miscUsages": [{
			"regexp": "^<<basepath>>/assets/.+\\.sql$",
			"usedBy": [{"pkgPath": "example.com/demo/assets", "objNames": ["Query"]}]
		}]
	}`)
	res := runJSON(t, "-cfgpath="+cfgPath, "assets/query.sql")

	want := map[string]string{"default:example.com/demo/assets": "^TestQuery$"}
	if got := res.runRegexes(); !reflect.DeepEqual(got, want) {
		t.Errorf("run regexes = %v, want %v", got, want)
	}
}

func TestCLI_GoTestRun(t *testing.T) {
	stdout, stderr, err := runCLI(t, "-patterns=./chain", "-gotestrun", "-gotestargs=-v", "chain/leaf.go")
	if err != nil {
		t.Fatalf("CLI failed: %v\n%s", err, stderr)
	}
	if !strings.Contains(stdout, "--- PASS: TestLeaf") {
		t.Errorf("TestLeaf was not run:\n%s", stdout)
	}
	if strings.Contains(stdout, "TestOther") {
		t.Errorf("TestOther was run but is unaffected:\n%s", stdout)
	}
}

func TestCLI_GoTestRunWithSeveralArgs(t *testing.T) {
	stdout, stderr, err := runCLI(t, "-patterns=./chain", "-gotestrun", "-gotestargs=-v -count 2", "chain/leaf.go")
	if err != nil {
		t.Fatalf("CLI failed: %v\n%s", err, stderr)
	}
	if got := strings.Count(stdout, "--- PASS: TestLeaf"); got != 2 {
		t.Errorf("TestLeaf ran %d times, want 2:\n%s", got, stdout)
	}
}

func TestCLI_OutputEmptyGroupsFlag(t *testing.T) {
	res := runJSON(t, "-patterns=./chainext", "-outputemptygroups", "iface/impl.go")
	if len(res.Groups) != 1 || res.Groups[0].Name != "default" {
		t.Errorf("groups = %+v, want only an empty default group", res.Groups)
	}
}

func TestCLI_DeletedInputFile(t *testing.T) {
	tests := []struct {
		name, input string
		want        map[string]string
	}{
		{
			name:  "Go file selects the rest of its package",
			input: "chainext/deleted.go",
			want:  map[string]string{"default:example.com/demo/chainext": "^.*"},
		},
		{
			name:  "file that no rule knows selects everything",
			input: "chainext/deleted.sql",
			want:  map[string]string{"default:example.com/demo/chainext": "^.*"},
		},
		{
			name:  "file in a deleted directory",
			input: "deleted/deleted.go",
			want:  map[string]string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, err := runCLI(t, "-patterns=./chainext", tt.input)
			if err != nil {
				t.Fatalf("CLI failed: %v\n%s", err, stderr)
			}
			var res result
			if err := json.Unmarshal([]byte(stdout), &res); err != nil {
				t.Fatalf("invalid JSON: %v\n%s", err, stdout)
			}
			if got := res.runRegexes(); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("run regexes = %v, want %v", got, tt.want)
			}
			// A mistyped path looks the same as a deleted file, so it must not go unnoticed.
			if !strings.Contains(stderr, tt.input) {
				t.Errorf("stderr does not mention %q: %q", tt.input, stderr)
			}
		})
	}
}

func TestCLI_EverythingSelected(t *testing.T) {
	stdout, stderr, err := runCLI(t, "-patterns=./chain", "go.mod")
	if err != nil {
		t.Fatalf("CLI failed: %v\n%s", err, stderr)
	}
	// With -cover, stderr also has a warning about GOCOVERDIR.
	if want := "note: everything selected: go.mod changed\n"; !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want it to contain %q", stderr, want)
	}
	var res result
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	want := map[string]string{"default:example.com/demo/chain": "^.*"}
	if got := res.runRegexes(); !reflect.DeepEqual(got, want) {
		t.Errorf("run regexes = %v, want %v", got, want)
	}
}

func TestCLI_AbsolutePath(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", "testdata", "demo", "chain", "leaf.go"))
	if err != nil {
		t.Fatal(err)
	}
	res := runJSON(t, "-patterns=./chainext", path)
	want := map[string]string{"default:example.com/demo/chainext": "^TestUseLeaf$"}
	if got := res.runRegexes(); !reflect.DeepEqual(got, want) {
		t.Errorf("run regexes = %v, want %v", got, want)
	}
}

func TestCLI_Ignore(t *testing.T) {
	t.Run("flag", func(t *testing.T) {
		res := runJSON(t, "-patterns=./chain", "-ignore=*.yaml, docs/...", "docs/x.txt", "a.yaml")
		if got := res.runRegexes(); len(got) != 0 {
			t.Errorf("run regexes = %v, want none", got)
		}
	})
	t.Run("config file", func(t *testing.T) {
		cfgPath := writeConfig(t, `{"patterns": ["./chain"], "ignore": ["*.yaml"]}`)
		res := runJSON(t, "-cfgpath="+cfgPath, "a.yaml")
		if got := res.runRegexes(); len(got) != 0 {
			t.Errorf("run regexes = %v, want none", got)
		}
	})
}

// demoRepo returns a copy of the demo module in a git repository, with a change of chain.Leaf that is not committed.
func demoRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "testdata", "demo"))); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "base")

	const leaf = "package chain\n\nfunc Leaf() int { return 2 - 1 }\n"
	if err := os.WriteFile(filepath.Join(dir, "chain", "leaf.go"), []byte(leaf), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func TestCLI_Since(t *testing.T) {
	t.Parallel()
	dir := demoRepo(t)
	want := map[string]string{
		"default:example.com/demo/chain":    "^(TestLeaf|TestMid|TestTop)$",
		"default:example.com/demo/chainext": "^TestUseLeaf$",
	}
	cfgPath := writeConfig(t, `{"since": "main", "patterns": ["./chain", "./chainext"]}`)
	for name, args := range map[string][]string{
		"flag": {"-since=main", "-patterns=./chain,./chainext"}, "config file": {"-cfgpath=" + cfgPath},
	} {
		stdout, stderr, err := runCLIIn(t, dir, "", args...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, stderr)
		}
		if got := parseResult(t, stdout).runRegexes(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: run regexes = %v, want %v", name, got, want)
		}
	}

	stdout, stderr, err := runCLIIn(t, dir, "", "-since=main", "-patterns=./chain", "-gotestrun", "-gotestargs=-v")
	if err != nil || !strings.Contains(stdout, "--- PASS: TestLeaf") || strings.Contains(stdout, "TestOther") {
		t.Errorf("error %v, want only the affected tests to run:\n%s\n%s", err, stdout, stderr)
	}

	stdout, stderr, err = runCLIIn(t, dir, "", "-since=origin/main")
	if err == nil || stdout != "" || !strings.Contains(stderr, `git doesn't know "origin/main"`) {
		t.Errorf("error %v, stdout %q, stderr %q, want an error about the ref", err, stdout, stderr)
	}
}

func TestCLI_Diff(t *testing.T) {
	t.Parallel()
	dir := demoRepo(t)
	diff := git(t, dir, "diff")
	diffPath := filepath.Join(t.TempDir(), "change.diff")
	if err := os.WriteFile(diffPath, []byte(diff), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgPath := writeConfig(t, `{"diff": "`+filepath.ToSlash(diffPath)+`", "patterns": ["./chain"]}`)

	want := map[string]string{"default:example.com/demo/chain": "^(TestLeaf|TestMid|TestTop)$"}
	for _, tt := range []struct {
		name, dir, stdin string
		args             []string
	}{
		{"stdin", dir, diff, []string{"-diff=-", "-patterns=./chain"}},
		{"file", dir, "", []string{"-diff=" + diffPath, "-patterns=./chain"}},
		{"config file", dir, "", []string{"-cfgpath=" + cfgPath}},
		{"from another folder", filepath.Join(dir, "chain"), diff, []string{"-diff=-", "-relativepath=..", "-moduledir=..", "-patterns=./chain"}},
	} {
		stdout, stderr, err := runCLIIn(t, tt.dir, tt.stdin, tt.args...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", tt.name, err, stderr)
		}
		if got := parseResult(t, stdout).runRegexes(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: run regexes = %v, want %v", tt.name, got, want)
		}
	}

	// An empty diff is right if nothing changed, but also what a failed command leaves behind.
	stdout, stderr, err := runCLIIn(t, dir, "", "-diff=-", "-patterns=./chain")
	if err != nil {
		t.Fatalf("empty diff: %v\n%s", err, stderr)
	}
	if got := parseResult(t, stdout).runRegexes(); len(got) != 0 {
		t.Errorf("empty diff: run regexes = %v, want none", got)
	}
	if !strings.Contains(stderr, "note: the diff is empty") {
		t.Errorf("empty diff: stderr = %q, want a note", stderr)
	}

	// -testall doesn't depend on the changes, so a missing diff must not stop it.
	stdout, stderr, err = runCLIIn(t, dir, "", "-diff=missing.diff", "-testall", "-patterns=./chain")
	if err != nil {
		t.Errorf("-testall: %v\n%s", err, stderr)
	} else if got := parseResult(t, stdout).runRegexes(); got["default:example.com/demo/chain"] != "^.*" {
		t.Errorf("-testall: run regexes = %v, want all tests", got)
	}
}

// Mistakes end with an error and without output, so that a script doesn't go on with an empty selection.
func TestCLI_SourceErrors(t *testing.T) {
	t.Parallel()
	dir := demoRepo(t)
	diff := git(t, dir, "diff")
	since := writeConfig(t, `{"since": "main"}`)
	for _, tt := range []struct {
		name, stdin, want string
		args              []string
	}{
		{"other version", strings.ReplaceAll(diff, "2 - 1", "3 - 1"), "the diff doesn't match chain/leaf.go: line ", []string{"-diff=-"}},
		{"other folder", diff, "chain/leaf.go doesn't exist. The paths of a diff are relative to -relativepath", []string{"-diff=-", "-relativepath=chain"}},
		{"missing diff", "", "missing.diff", []string{"-diff=missing.diff"}},
		// This is what a script passes if its variable isn't set.
		{"empty since", "", "-since is empty", []string{"-since="}},
		{"empty diff name", "", "-diff is empty", []string{"-diff", "", "-cfgpath=" + since}},
		{"since and file", "", "use only one of -since, -diff and a list of files, not -since=main and chain/leaf.go", []string{"-cfgpath=" + since, "chain/leaf.go", "chain/mid.go"}},
		{"since and diff", "", "not -since=main and -diff=-", []string{"-cfgpath=" + since, "-diff=-"}},
		{"all", "", "not -since=main, -diff=- and chain/leaf.go", []string{"-cfgpath=" + since, "-diff=-", "chain/leaf.go"}},
	} {
		stdout, stderr, err := runCLIIn(t, dir, tt.stdin, tt.args...)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			t.Errorf("%s: error = %v, want exit code 1", tt.name, err)
		}
		if stdout != "" || !strings.Contains(stderr, tt.want) {
			t.Errorf("%s: stdout %q, stderr %q, want only an error with %q", tt.name, stdout, stderr, tt.want)
		}
	}
}

func TestCLI_DeletedFileMatchesMiscUsage(t *testing.T) {
	cfgPath := writeConfig(t, `{
		"patterns": ["./assets"],
		"miscUsages": [{
			"regexp": "\\.sql$",
			"usedBy": [{"pkgPath": "example.com/demo/assets", "objNames": ["Query"]}]
		}]
	}`)
	res := runJSON(t, "-cfgpath="+cfgPath, "assets/deleted.sql")

	want := map[string]string{"default:example.com/demo/assets": "^TestQuery$"}
	if got := res.runRegexes(); !reflect.DeepEqual(got, want) {
		t.Errorf("run regexes = %v, want %v", got, want)
	}
}
