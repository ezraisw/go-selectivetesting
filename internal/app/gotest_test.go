package app

import (
	"reflect"
	"testing"
)

func TestSplitArgs(t *testing.T) {
	tests := []struct {
		name, args string
		want       []string
	}{
		{"empty", "", nil},
		{"only spaces", "  ", nil},
		{"several arguments", " -race  -count 2 ", []string{"-race", "-count", "2"}},
		{"double quotes", `-ldflags="-s -w" -v`, []string{"-ldflags=-s -w", "-v"}},
		{"single quotes", `'-ldflags=-X "a=b c"'`, []string{`-ldflags=-X "a=b c"`}},
		{"empty quoted argument", `-tags ""`, []string{"-tags", ""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := splitArgs(tt.args)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("splitArgs(%q) = %q, want %q", tt.args, got, tt.want)
			}
		})
	}
}

func TestSplitArgs_UnclosedQuote(t *testing.T) {
	if got, err := splitArgs(`-run "TestA`); err == nil {
		t.Errorf("splitArgs() = %q, want an error", got)
	}
}
