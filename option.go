package selectivetesting

type Option func(*FileAnalyzer)

func WithModuleDir(moduleDir string) Option {
	return func(fa *FileAnalyzer) {
		fa.moduleDir = moduleDir
	}
}

func WithPatterns(patterns ...string) Option {
	return func(fa *FileAnalyzer) {
		fa.patterns = patterns
	}
}

// WithDepth limits how many links are followed from a changed declaration. Affected tests that are further away are
// missed. The default is 0, and 0 or less means unlimited.
func WithDepth(depth int) Option {
	return func(fa *FileAnalyzer) {
		fa.depth = depth
	}
}

func WithBuildFlags(buildFlags ...string) Option {
	return func(fa *FileAnalyzer) {
		fa.buildFlags = buildFlags
	}
}

func WithMiscUsages(miscUsages ...MiscUsage) Option {
	return func(fa *FileAnalyzer) {
		fa.miscUsages = miscUsages
	}
}

// WithSince selects the tests that are affected by the changes since a commit, branch or tag. That is everything that
// differs between the working tree and the commit where the two parted. It replaces the list of files. Load fails if git
// can't tell.
func WithSince(ref string) Option {
	return func(fa *FileAnalyzer) {
		fa.since = &ref
	}
}

// WithDiff selects the tests that are affected by the changes in a unified diff. The files on disk have to be the new
// version. The paths in the diff are relative to baseDir. It replaces the list of files. Load fails if the diff can't be
// read or doesn't match the files.
func WithDiff(diff []byte, baseDir string) Option {
	return func(fa *FileAnalyzer) {
		fa.diff = &diffSource{diff, baseDir}
	}
}

// WithIgnore adds patterns of files that don't affect tests. Changed files that no rule knows select every test, unless
// they match one of these. A pattern without a slash matches the name of the file, one that ends in "/..." matches
// everything below that folder, and any other matches the path from the folder of the module.
//
// With WithSince, it also exempts files that git can't compare, such as generated ones that it ignores.
func WithIgnore(patterns ...string) Option {
	return func(fa *FileAnalyzer) {
		fa.ignore = patterns
	}
}

func WithTestAll(testAll bool) Option {
	return func(fa *FileAnalyzer) {
		fa.testAll = testAll
	}
}
