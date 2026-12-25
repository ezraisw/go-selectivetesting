package util

import "testing"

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
