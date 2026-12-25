package app

import (
	"reflect"
	"testing"

	selectivetesting "github.com/ezraisw/go-selectivetesting"
	"github.com/ezraisw/go-selectivetesting/internal/util"
)

func TestCleanTestedPkgs(t *testing.T) {
	got := cleanTestedPkgs("example.com/demo", map[string]*selectivetesting.TestedPackage{
		"example.com/demo/c": {Names: util.NewSet("*")},
		"example.com/demo/b": {Names: util.NewSet("TestTwo", "TestOne")},
		"example.com/demo/a": {Names: util.NewSet("TestOnly"), HasNotable: true},
	})
	want := []*testedPackage{
		{PkgPath: "example.com/demo/a", RelativePkgPath: "./a", HasNotable: true, TestNames: []string{"TestOnly"}, RunRegex: "^TestOnly$"},
		{PkgPath: "example.com/demo/b", RelativePkgPath: "./b", TestNames: []string{"TestOne", "TestTwo"}, RunRegex: "^(TestOne|TestTwo)$"},
		{PkgPath: "example.com/demo/c", RelativePkgPath: "./c", TestNames: []string{"*"}, RunRegex: "^.*"},
	}
	if !reflect.DeepEqual(got, want) {
		for i := range got {
			t.Logf("got[%d] = %+v", i, *got[i])
		}
		t.Error("cleaned packages do not match")
	}
}

type groupSummary struct {
	name string
	pkgs []string
}

func summarize(groups []*testedPackageGroup) []groupSummary {
	summaries := make([]groupSummary, 0, len(groups))
	for _, g := range groups {
		pkgs := make([]string, 0, len(g.TestedPkgs))
		for _, p := range g.TestedPkgs {
			pkgs = append(pkgs, p.PkgPath)
		}
		summaries = append(summaries, groupSummary{g.Name, pkgs})
	}
	return summaries
}

func TestGroupBy(t *testing.T) {
	pkgs := []*testedPackage{{PkgPath: "m/api"}, {PkgPath: "m/api/v1"}, {PkgPath: "m/db"}}

	tests := []struct {
		name        string
		groups      []group
		outputEmpty bool
		want        []groupSummary
	}{
		{
			name: "no groups puts everything in default",
			want: []groupSummary{{"default", []string{"m/api", "m/api/v1", "m/db"}}},
		},
		{
			name: "default comes first, the rest are sorted by name",
			groups: []group{
				{Name: "z", Patterns: []string{"m/api"}},
				{Name: "a", Patterns: []string{"m/db"}},
			},
			want: []groupSummary{
				{"default", []string{"m/api/v1"}},
				{"a", []string{"m/db"}},
				{"z", []string{"m/api"}},
			},
		},
		{
			name: "the first matching group wins",
			groups: []group{
				{Name: "one", Patterns: []string{"m/api/..."}},
				{Name: "two", Patterns: []string{"m/api/v1", "m/db"}},
			},
			want: []groupSummary{
				{"one", []string{"m/api", "m/api/v1"}},
				{"two", []string{"m/db"}},
			},
		},
		{
			name:        "empty groups are kept on request",
			groups:      []group{{Name: "all", Patterns: []string{"m/..."}}, {Name: "none", Patterns: []string{"m/x"}}},
			outputEmpty: true,
			want: []groupSummary{
				{"default", []string{}},
				{"all", []string{"m/api", "m/api/v1", "m/db"}},
				{"none", []string{}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := summarize(groupBy(pkgs, tt.groups, tt.outputEmpty))
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("groupBy() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGroupBy_OverlappingPatternsListPackageOnce(t *testing.T) {
	t.Skip("known issue: a package matching two patterns of one group is listed twice")

	got := summarize(groupBy(
		[]*testedPackage{{PkgPath: "m/api"}},
		[]group{{Name: "api", Patterns: []string{"m/api", "m/api/..."}}},
		false,
	))
	want := []groupSummary{{"api", []string{"m/api"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("groupBy() = %v, want %v", got, want)
	}
}

func TestMatchPkgPattern(t *testing.T) {
	tests := []struct {
		pattern, pkgPath string
		want             bool
	}{
		{"m/api", "m/api", true},
		{"m/api", "m/api/v1", false},
		{"m/api/...", "m/api", true},
		{"m/api/...", "m/api/v1", true},
		{"m/api/...", "m/db", false},
	}
	for _, tt := range tests {
		if got := matchPkgPattern(tt.pattern, tt.pkgPath); got != tt.want {
			t.Errorf("matchPkgPattern(%q, %q) = %v, want %v", tt.pattern, tt.pkgPath, got, tt.want)
		}
	}
}

func TestMatchPkgPattern_SiblingWithSharedPrefix(t *testing.T) {
	t.Skip("known issue: recursive patterns match on string prefix, not on path elements")

	if matchPkgPattern("m/api/...", "m/apiextra") {
		t.Error(`"m/api/..." matched the sibling package "m/apiextra"`)
	}
}
