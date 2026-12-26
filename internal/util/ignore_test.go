package util

import "testing"

func TestMatchFilePattern(t *testing.T) {
	tests := []struct {
		pattern, path string
		want          bool
	}{
		// Without a slash, it is for the file name.
		{"*.md", "README.md", true},
		{"*.md", "docs/a.md", true},
		{"*.md", "docs/a.mdx", false},
		{"LICENSE*", "vendor/x/LICENSE.txt", true},
		// Ending in "/...", it is for everything below the folder.
		{"docs/...", "docs/a/b.txt", true},
		{"docs/...", "docs2/a", false},
		{".github/...", ".github/workflows/x.yml", true},
		// Any other is for the whole path.
		{"docs/*.txt", "docs/a.txt", true},
		{"docs/*.txt", "docs/a/b.txt", false},
		{"docs/*.txt", "x/docs/a.txt", false},
		// Not a valid pattern.
		{"[", "[", false},
	}
	for _, tt := range tests {
		if got := MatchFilePattern(tt.pattern, tt.path); got != tt.want {
			t.Errorf("MatchFilePattern(%q, %q) = %v, want %v", tt.pattern, tt.path, got, tt.want)
		}
	}
}
