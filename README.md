# go-selectivetesting

Perform selective testing on a Go project based on a list of input files and usage information.

## What to Expect

> If a change can affect the result of a test, that test is selected. Selecting an unaffected test is allowed. Missing an affected one is a bug.

This holds when `-depth` is not limited, for the operating system, architecture and build flags used in the analysis. The exceptions are:

- Anything outside the module's files: databases, network services, environment variables.
- Tests that start another program, or read files outside their own package's `testdata/` without embedding them. `miscUsages` covers these by hand.
- Tests that depend on source line numbers, or on another test having run first.
- Tests that depend on which of two packages initializes first, if neither imports the other. A new import can change that order.
- Assembly that calls a Go function of another package.
- Mistakes that only `go vet` reports. `go test` runs some of its checks first and then fails the whole package, even for code no test uses. Run `go vet ./...` separately.
- Mistakes that only the compiler reports, but not Go's type checker, such as `go:embed` for a variable of the wrong type. Run `go build ./...` separately.
- What a change removed, because the new code alone doesn't show it: declarations, imports, and calls in the initializer of a package variable. The same goes for named imports that were added.

[EXPECTATIONS.md](testdata/playground/EXPECTATIONS.md) shows this on a small shop: which tests each kind of change selects, and why. The tests of this repository check that it is true.

## CLI

### Installation

Run the following command:

```
$ go install github.com/ezraisw/go-selectivetesting/cmd/selectivetesting@latest
```

### Configuration

The following flag arguments can be passed in to the CLI command.

```
$ selectivetesting -relativepath="../" -prettyoutput -patterns="./..." pkg/package1/changedfile1.go pkg/package1/changedfile2.go pkg/package2/changedfile3.go
```

- `-analyzeroutpath=<string>`
  Path to output debug information for analyzer.
- `-basepkg=<string>`
  Base package path/module name, will be used instead of &lt;modulepath&gt;/go.mod.
- `-buildflags=<string,string,...>`
  Build flags to use.
- `-cfgpath=<string>`
  Config file to use for command configuration.
- `-depth=<int>`
  Maximum depth of the test search from input files. Unlimited if not set, or if 0 or less. With a limit, affected tests that are further away are missed, and the search is not faster.
- `-gotestargs=<string>`
  The arguments to pass to the go test command, separated by spaces. Quote arguments that contain spaces, e.g. `-gotestargs="-v -ldflags='-s -w'"`. The arguments will be put at the end of the command.
- `-gotestparallel=int`
  Maximum number of parallel go test processes. If not set, it will run the test in series.
- `-gotestrun`
  Whether to run go test with the result of the output. Will output the testing information instead.
- `-ignore=<string,string,...>`
  Patterns of files that don't affect tests, such as `*.yaml` or `docs/...`. See [Input Files](#input-files).
- `-moduledir=<string>`
  Path to the directory of the module.
- `-patterns=<string,string,...>`
  Patterns to use for package search.
- `-prettyoutput`
  Whether to output indented json. Will be ignored if -gotestrun is set.
- `-relativepath=<string>`
  Relative path from current working directory for input files.
- `-testall`
  Override output with list of all packages within its groups.
- `-outputemptygroups`
  Whether to output untested groups as a group with empty arrays. Default group included.

A configuration JSON file can also be passed in instead with `-cfgpath=<string>`.

```json
{
  "relativePath": "../",
  "prettyOutput": true,
  "patterns": ["./..."],
  "moduleDir": ".",
  "buildFlags": ["mycustombuildflag"],
  "ignore": ["*.yaml", "docs/..."],
  "testAll": false,
  "analyzerOutPath": "analyzer.json",
  "goTest": {
    "run": true,
    "args": "-race -count 2",
    "parallel": 10
  },
  "groups": [
    {
      "name": "entity-model",
      "patterns": ["github.com/ezraisw/examplerepo/pkg/entity"]
    },
    {
      "name": "httphandler",
      "patterns": ["github.com/ezraisw/examplerepo/pkg/http/handler/..."]
    },
    {
      "name": "repo-external",
      "patterns": [
        "github.com/ezraisw/examplerepo/pkg/grpc",
        "github.com/ezraisw/examplerepo/pkg/repository"
      ]
    },
    {
      "name": "usecase",
      "patterns": ["github.com/ezraisw/examplerepo/pkg/usecase/..."]
    }
  ],
  "outputEmptyGroups": true,
  "miscUsages": [
    {
      "regexp": "^<<basepath>>/migration/.+\\.sql$",
      "usedBy": [
        {
          "pkgPath": "github.com/ezraisw/go-selectivetesting/example1/...",
          "all": true
        },
        {
          "pkgPath": "github.com/ezraisw/go-selectivetesting/example2/sub",
          "objNames": ["FuncUsingNonGoFiles1", "FuncUsingNonGoFiles2"]
        },
        {
          "pkgPath": "github.com/ezraisw/go-selectivetesting/example2/sub",
          "fileNames": ["foo.go", "bar.go"]
        }
      ]
    }
  ]
}
```

### Input Files

Pass every changed file, not only Go files. All rules that know a file are added together:

| Changed file | Selected tests |
|---|---|
| Matches `miscUsages` | What the configuration says |
| Go file, also of a module in a workspace or a local `replace` | Those that use its declarations, directly or not |
| Deleted Go file, or one excluded by build constraints | As if everything left in its package changed. For a `_test.go` file: all of its package |
| Embedded with `go:embed` | Those that use the variable |
| Assembly or C file, Go file that uses cgo, or any file of a vendored package | All that depend on its package. For a C header: also all that depend on any package that uses cgo |
| Below a `testdata/` folder | All of the package next to it. If that has no tests: all that depend on it. If there is no package: all below that folder |
| `go.mod`, `go.sum`, `go.work`, `vendor/modules.txt`, and the `go.mod` of a local module | All |
| Folder with packages or a module in it, which is how git lists a changed submodule | All, with a note on stderr |
| None of these, in another local module | All that depend on that module |
| None of these | **All**, with a note on stderr |

If no rule knows a file, it is left out only if it can't matter:

- It belongs to no module that is used.
- It belongs to a package that the packages in `-patterns` don't depend on. A file belongs to the closest package above it, so if the root of the module holds such a package, that can be many files.
- It matches the ignore list: `*.md`, `LICENSE*`, `.gitignore`, `.editorconfig`, `.github/...`, and what you add with `-ignore`. A pattern without a slash matches the file name, one that ends in `/...` matches everything below that folder, and any other matches the path from the module folder.

The module is the closest folder with a `go.mod`, starting at `-moduledir`. If there is none, as in the root of some workspaces, `-moduledir` itself takes its place, and `-basepkg` is needed.

Input files that no longer exist are treated as deleted, with a warning on stderr.

The packages must compile. Otherwise the command fails, since tests could be missed.

### Methods and Interfaces

A method can be called without its name appearing anywhere, through an interface or reflection. So when a method changes, everything that uses its type is reached: whoever calls the method needs a value of that type. This also covers interfaces such as `http.Handler` and test suites.

Tests that only use a mock are not selected when the real implementation changes.

With a limited `-depth`, the way through the type takes more steps than a direct call.

### Startup Code

`init` functions, blank imports, and package variables whose initializer can run code affect every program that contains their package. When one of them is affected, all tests of the packages that depend on it are selected.

### JSON Output

If you choose not to use `-gotestrun`, the application will output a JSON containing all the testing groups.

Tests are all functions that `go test` runs by default: `Test*`, `Fuzz*` with its seed inputs, and `Example*` with an expected output.

```json
{
  "uniqueTestCount": 17,
  "groups": [
    {
      "name": "default",
      "testedPkgs": []
    },
    {
      "name": "entity-model",
      "testedPkgs": [
        {
          "pkgPath": "github.com/ezraisw/examplerepo/pkg/entity",
          "relativePkgPath": "./pkg/entity",
          "hasNotable": true,
          "testNames": ["TestNewWishlist", "TestWishlist_Model"],
          "runRegex": "^(TestNewWishlist|TestWishlist_Model)$"
        }
      ]
    },
    {
      "name": "httphandler",
      "testedPkgs": [
        {
          "pkgPath": "github.com/ezraisw/examplerepo/pkg/http/handler/api/v1/wishlist",
          "relativePkgPath": "./pkg/http/handler/api/v1/wishlist",
          "hasNotable": false,
          "testNames": [
            "TestHandler_CreateWishlist",
            "TestHandler_DeleteWishlist"
          ],
          "runRegex": "^(TestHandler_CreateWishlist|TestHandler_DeleteWishlist)$"
        }
      ]
    },
    {
      "name": "repo-external",
      "testedPkgs": [
        {
          "pkgPath": "github.com/ezraisw/examplerepo/pkg/repository",
          "relativePkgPath": "./pkg/repository",
          "hasNotable": false,
          "testNames": [
            "TestWishlist_Create",
            "TestWishlist_Delete",
            "TestWishlist_GetAllByProductSizeSummaryID",
            "TestWishlist_GetByID",
            "TestWishlist_GetByProductSizeSummaryIDAndUserID",
            "TestWishlist_GetByProductTypeAndProductCode",
            "TestWishlist_ListUserWishlists"
          ],
          "runRegex": "^(TestWishlist_Create|TestWishlist_Delete|TestWishlist_GetAllByProductSizeSummaryID|TestWishlist_GetByID|TestWishlist_GetByProductSizeSummaryIDAndUserID|TestWishlist_GetByProductTypeAndProductCode|TestWishlist_ListUserWishlists)$"
        }
      ]
    },
    {
      "name": "usecase",
      "testedPkgs": [
        {
          "pkgPath": "github.com/ezraisw/examplerepo/pkg/usecase/wishlist",
          "relativePkgPath": "./pkg/usecase/wishlist",
          "hasNotable": false,
          "testNames": [
            "TestWishlistUsecase_CreateWishlist",
            "TestWishlistUsecase_DeleteWishlist",
            "TestWishlistUsecase_GetUserWishlistDetail",
            "TestWishlistUsecase_GetWishlist",
            "TestWishlistUsecase_ListUserWishlists",
            "TestWishlistUsecase_ProcessGeneralPriceUpdate"
          ],
          "runRegex": "^(TestWishlistUsecase_CreateWishlist|TestWishlistUsecase_DeleteWishlist|TestWishlistUsecase_GetUserWishlistDetail|TestWishlistUsecase_GetWishlist|TestWishlistUsecase_ListUserWishlists|TestWishlistUsecase_ProcessGeneralPriceUpdate)$"
        }
      ]
    }
  ]
}
```

## Manual Usage

If you instead want to do your own procedures, you can follow these instructions.

### Dependency Installation

```
$ go get github.com/ezraisw/go-selectivetesting
```
