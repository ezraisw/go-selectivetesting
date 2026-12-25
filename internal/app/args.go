package app

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ezraisw/go-selectivetesting"
)

func parseArgs() (cfg config, notablePaths []string, err error) {
	var (
		cfgPath     string
		cfgFromFlag config
	)

	flag.StringVar(&cfgPath, "cfgpath", "", "Config file to use for command configuration.")

	flag.StringVar(&cfgFromFlag.RelativePath, "relativepath", "", "Relative path from current working directory for input files.")
	flag.BoolVar(&cfgFromFlag.PrettyOutput, "prettyoutput", false, "Whether to output indented json. Will be ignored if -gotestrun is set.")
	flag.Var(&cfgFromFlag.Patterns, "patterns", "Patterns to use for package search.")
	flag.StringVar(&cfgFromFlag.ModuleDir, "moduledir", "", "Path to the directory of the module.")
	flag.StringVar(&cfgFromFlag.BasePkg, "basepkg", "", "Base package path/module name, will be used instead of <modulepath>/go.mod.")
	flag.IntVar(&cfgFromFlag.Depth, "depth", 0, "Maximum depth of the test search from input files. Affected tests that are further away are missed. Unlimited if not set.")
	flag.Var(&cfgFromFlag.BuildFlags, "buildflags", "Build flags to use.")
	flag.BoolVar(&cfgFromFlag.TestAll, "testall", false, "Override output with list of all packages within its groups.")
	flag.StringVar(&cfgFromFlag.AnalyzerOutPath, "analyzeroutpath", "", "Path to output debug information for analyzer.")
	flag.BoolVar(&cfgFromFlag.GoTest.Run, "gotestrun", false, "Whether to run go test with the result of the output. Will output the testing information instead.")
	flag.StringVar(&cfgFromFlag.GoTest.Args, "gotestargs", "", "The arguments to pass to the go test command, separated by spaces. Quote arguments that contain spaces. The arguments will be put at the end of the command.")
	flag.IntVar(&cfgFromFlag.GoTest.Parallel, "gotestparallel", 0, "Maximum number of parallel go test processes. If not set, it will run the test in series.")
	flag.BoolVar(&cfgFromFlag.OutputEmptyGroups, "outputemptygroups", false, "Whether to output untested groups as a group with empty arrays. Default group included.")

	flag.Parse()

	var cfgFromFile config
	if cfgPath != "" {
		cfgFile, err := os.Open(cfgPath)
		if err != nil {
			return config{}, nil, err
		}
		if err := json.NewDecoder(cfgFile).Decode(&cfgFromFile); err != nil {
			return config{}, nil, err
		}
	}

	cfg = cfgMerge(cfgFromFile, cfgFromFlag)

	notablePaths = make([]string, 0)
	for i := 0; i < flag.NArg(); i++ {
		notablePaths = append(notablePaths, flag.Arg(i))
	}

	return cfg, notablePaths, nil
}

func forAnalyzer(cfg config, inputPaths []string) (string, []string, []selectivetesting.Option, error) {
	basePkg, err := cfg.getBasePkg()
	if err != nil {
		return "", nil, nil, fmt.Errorf("error while getting base package: %w", err)
	}

	inputBasePath, err := cfg.getInputBasePath()
	if err != nil {
		return "", nil, nil, fmt.Errorf("error while getting base path: %w", err)
	}

	absInputPaths := make([]string, 0, len(inputPaths))
	for _, input := range inputPaths {
		absInput := filepath.Join(inputBasePath, input)
		absInputPaths = append(absInputPaths, absInput)

		_, err := os.Stat(absInput)
		if errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "warning: %s does not exist, treating it as deleted\n", input)
			siblings, err := goFilesBeside(absInput)
			if err != nil {
				return "", nil, nil, fmt.Errorf("error listing files beside %s: %w", input, err)
			}
			absInputPaths = append(absInputPaths, siblings...)
		} else if err != nil {
			return "", nil, nil, fmt.Errorf("error checking file: %w", err)
		}
	}

	pathReplacements := map[string]string{
		"<<basepath>>": inputBasePath,
	}

	options, err := cfg.asOptions(pathReplacements)
	if err != nil {
		return "", nil, nil, fmt.Errorf("error setting options: %w", err)
	}

	return basePkg, absInputPaths, options, nil
}

// goFilesBeside returns the Go files in the directory of a deleted Go file. What the file declared
// is no longer known, so the rest of its package has to be treated as changed.
func goFilesBeside(deletedPath string) ([]string, error) {
	if filepath.Ext(deletedPath) != ".go" {
		return nil, nil
	}

	dir := filepath.Dir(deletedPath)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var goFiles []string
	for _, entry := range entries {
		if !entry.IsDir() && filepath.Ext(entry.Name()) == ".go" {
			goFiles = append(goFiles, filepath.Join(dir, entry.Name()))
		}
	}
	return goFiles, nil
}
