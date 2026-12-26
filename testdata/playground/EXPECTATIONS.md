# What to expect

This shop shows which tests a change selects. The table below is read by `playground_test.go`, so it can't go out of date.

## The contract

> If a change can affect the result of a test, that test is selected. Selecting an unaffected test is allowed. Missing an affected one is a bug.

"Test" means whatever `go test` runs by default: `Test*`, `Fuzz*` (with its seed inputs) and `Example*` functions with an expected output.

The contract holds when `depth` is unlimited, for the operating system, architecture and build flags used in the analysis.

Exceptions:

- Anything outside the module's files: databases, network services, environment variables.
- Tests that start another program, or read files outside their own package's `testdata/` without embedding them. `miscUsages` covers these by hand.
- Tests that depend on source line numbers, or on another test having run first.
- Tests that depend on which of two packages initializes first, if neither imports the other. A new import can change that order.
- Assembly that calls a Go function of another package.
- Mistakes that only `go vet` reports. `go test` runs some of its checks first and then fails the whole package, even for code no test uses. Run `go vet ./...` separately.
- Mistakes that only the compiler reports, but not Go's type checker, such as `go:embed` for a variable of the wrong type. Run `go build ./...` separately.
- With `-since`, files that git ignores and that were deleted, because nothing shows that they existed, and changes made by hand in a `vendor/` folder that git ignores. Also a `go.work` that git ignores or doesn't contain, which only gives a note.
- With `-diff`, whatever the diff doesn't show, such as untracked files, generated files that git ignores, or what options like `-w` hide.
- With a list of files, what a change removed, because the new code alone doesn't show it. That means declarations, imports, and calls in the initializer of a package variable. The same goes for named imports that were added.

## When a file changes

In a cell, `store` means every test of that package, `store.TestSave` one test, `*` every test, and "nothing" none. The root package is `shop`.

A row marked "known miss" describes what should happen, but doesn't yet. Its check fails once it works, so the mark has to be removed. `known_misses.txt` lists what the coverage check still misses. It is written by `go test -run TestPlayground_Coverage . -update`. At the moment there are no known misses in either place, and it should stay that way.

| Change | Must select | Must not select | Status | Why |
|---|---|---|---|---|
| `money/limits.go` | `money.TestMaxCents`, `money.TestPriceAlias` | `shipping` | | Constants and aliases are followed by name |
| `money/json.go` | `httpapi.TestGetOrder` | `shipping`, `cache` | | `encoding/json` calls `MarshalJSON` |
| `money/amount.go` | `money.TestAdd`, `shop.TestGiftPlugin` | `shipping` | | The plugin module uses `money` |
| `cache/get.go` | `cache.TestGet`, `store.TestSave`, `order.TestServiceSuite` | `money`, `shipping` | | Methods of generic types |
| `store/memory.go` | `store`, `httpapi.TestGetOrder`, `order.TestServiceSuite` | `order.TestPlaceWithMock`, `shipping` | | Only users of the real store can notice |
| `store/seed.sql` | `store.TestSeeded`, `httpapi.TestGetOrder` | `order.TestPlaceWithMock`, `shipping` | | Embedded file |
| `store/testdata/extra.sql` | `store`, `httpapi.TestGetOrder` | `order.TestPlaceWithMock`, `shipping` | | Two rules apply, the one for embedded files and the one for test data |
| `pricing/register.go` | `pricing`, `order`, `httpapi` | `shipping`, `money` | | `init()` runs in every package that depends on it |
| `httpapi/testdata/order.json` | `httpapi` | `order`, `store`, `shipping` | | Test data belongs to its package |
| `shipping/setup.go` | `shipping` | `money`, `order` | | `TestMain` runs for every test of the package |
| `native/c/twice.go` | `native/c` | `shipping` | | cgo |
| `native/asm/value.go` | `native/asm` | `shipping` | | Assembly calls Go |
| `native/asm/entry_amd64.s` | `native/asm` | `shipping` | | Assembly file of a package |
| `rates/rates.go` | `shipping` | `money`, `store` | | Module included through a local `replace` |
| `plugins/gift/gift.go` | `shop.TestGiftPlugin` | `shop.TestVersion`, `shipping` | | Same |
| `shop.go` | `shop.TestVersion`, `shop.ExampleVersion` | `shipping` | | Helper in an external test package, example |
| `sku.go` | `shop.FuzzParseSKU` | `shop.TestVersion`, `shipping` | | Fuzz test |
| `order/mock_test.go` | `order.TestPlaceWithMock` | `store`, `shipping` | | Test files are followed too |
| `go.mod` | `*` | | | Any dependency may have changed |
| `config.yaml` | `*` | | | No rule knows this file |
| `README.md` | nothing | `*` | | On the ignore list |

## When comparing versions

With `-since` or `-diff`, the old version of a file is known too. Then only what is different counts. The first column names an edit of the shop in `testdata/edits/`. Each one is checked both ways.

| Edit | Must select | Must not select | Status | Why |
|---|---|---|---|---|
| `add-function` | nothing | `*` | | Nothing calls it yet |
| `move-and-reformat` | nothing | `*` | | The code is the same |
| `change-one-function` | `store.TestSave`, `order.TestServiceSuite`, `httpapi.TestGetOrder` | `order.TestPlaceWithMock`, `pricing`, `shipping` | | Only `Memory.Find` is different |
| `change-one-test` | `shipping.TestCost` | `shipping.TestFree`, `money` | | The other tests in the file are the same |
| `change-half-price` | `pricing`, `order`, `httpapi` | `money`, `store`, `shipping` | | An `init` function registers `half`, so any dependent can reach it |
| `remove-marshal-json` | `httpapi.TestGetOrder` | `shipping`, `cache` | | The new code doesn't show it, but the JSON is different |
| `replace-import` | `order`, `httpapi.TestGetOrder` | `pricing`, `store`, `shipping` | | The code looks the same, but calls another package |
| `initializer-panics` | `cache`, `store`, `order`, `httpapi` | `money`, `pricing`, `shipping` | | The test programs crash before any test runs |
| `update-module` | `shipping` | `money`, `store`, `shop` | | Nothing else depends on `rates` |
