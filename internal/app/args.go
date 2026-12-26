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

	flag.StringVar(&cfgFromFlag.Since, "since", "", "Commit, branch or tag to compare with, such as origin/main. Finds the changes with git, instead of taking a list of files.")
	flag.StringVar(&cfgFromFlag.Diff, "diff", "", "File with a unified diff to take the changes from, instead of a list of files. Use - for stdin. The files on disk have to be the new version. Paths in the diff are relative to -relativepath.")
	flag.StringVar(&cfgFromFlag.RelativePath, "relativepath", "", "Relative path from current working directory for input files.")
	flag.BoolVar(&cfgFromFlag.PrettyOutput, "prettyoutput", false, "Whether to output indented json. Will be ignored if -gotestrun is set.")
	flag.Var(&cfgFromFlag.Patterns, "patterns", "Patterns to use for package search.")
	flag.StringVar(&cfgFromFlag.ModuleDir, "moduledir", "", "Path to the directory of the module.")
	flag.StringVar(&cfgFromFlag.BasePkg, "basepkg", "", "Base package path/module name, will be used instead of <modulepath>/go.mod.")
	flag.IntVar(&cfgFromFlag.Depth, "depth", 0, "Maximum depth of the test search from input files. Affected tests that are further away are missed. Unlimited if not set.")
	flag.Var(&cfgFromFlag.BuildFlags, "buildflags", "Build flags to use.")
	flag.Var(&cfgFromFlag.Ignore, "ignore", "Patterns of files that don't affect tests, such as *.yaml or docs/... Changed files that no rule knows select every test, unless they match one of these.")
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

	flag.Visit(func(f *flag.Flag) {
		// Without this, a script whose variable isn't set would select nothing.
		if (f.Name == "since" || f.Name == "diff") && f.Value.String() == "" && !cfg.TestAll {
			err = fmt.Errorf("-%s is empty. If its value comes from a variable, that isn't set", f.Name)
		}
	})
	if err != nil {
		return config{}, nil, err
	}

	notablePaths = make([]string, 0)
	for i := 0; i < flag.NArg(); i++ {
		notablePaths = append(notablePaths, flag.Arg(i))
	}

	return cfg, notablePaths, nil
}

func forAnalyzer(cfg config, inputPaths []string) (string, []string, []selectivetesting.Option, error) {
	if err := cfg.checkSources(inputPaths); err != nil {
		return "", nil, nil, err
	}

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
		absInput := input
		if !filepath.IsAbs(input) {
			absInput = filepath.Join(inputBasePath, input)
		}
		absInputPaths = append(absInputPaths, absInput)

		_, err := os.Stat(absInput)
		if errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "warning: %s does not exist, treating it as deleted\n", input)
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

	if cfg.Diff != "" && !cfg.TestAll {
		diff, err := readDiff(cfg.Diff)
		if err != nil {
			return "", nil, nil, fmt.Errorf("error reading the diff: %w", err)
		}
		options = append(options, selectivetesting.WithDiff(diff, inputBasePath))
	}

	return basePkg, absInputPaths, options, nil
}
