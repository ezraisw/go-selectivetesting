package util

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExists(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink("nowhere", link); err != nil {
		t.Skip(err)
	}
	for path, want := range map[string]bool{dir: true, link: true, filepath.Join(dir, "nowhere"): false} {
		if got := Exists(path); got != want {
			t.Errorf("Exists(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestIsBelowAndRelativeTo(t *testing.T) {
	for _, tt := range []struct {
		folder, path string
		below        bool
		relative     string
	}{
		{"/a", "/a/b/c.go", true, "b/c.go"},
		{"/a", "/a", false, "."},
		{"/a", "/ab/c.go", false, "../ab/c.go"},
		{"/a/b", "/a/c.go", false, "../c.go"},
		{"/", "/a", true, "a"},
	} {
		folder, path := filepath.FromSlash(tt.folder), filepath.FromSlash(tt.path)
		if got := IsBelow(path, folder); got != tt.below {
			t.Errorf("IsBelow(%q, %q) = %v, want %v", path, folder, got, tt.below)
		}
		if got := RelativeTo(folder, path); got != tt.relative {
			t.Errorf("RelativeTo(%q, %q) = %q, want %q", folder, path, got, tt.relative)
		}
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
		{"m/api/...", "m/apiextra", false},
		{"m/api/...", "m/db", false},
	}
	for _, tt := range tests {
		if got := MatchPkgPattern(tt.pattern, tt.pkgPath); got != tt.want {
			t.Errorf("MatchPkgPattern(%q, %q) = %v, want %v", tt.pattern, tt.pkgPath, got, tt.want)
		}
	}
}
