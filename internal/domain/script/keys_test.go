package script

import (
	"slices"
	"strings"
	"testing"
)

func TestKeyProblem_everyListedNameIsValid(t *testing.T) {
	for _, k := range playwrightKeys {
		if msg := keyProblem(k); msg != "" {
			t.Errorf("keyProblem(%q) = %q, want valid", k, msg)
		}
	}
}

// An alias is only a hint: it is never accepted as a key.
func TestKeyProblem_everyAliasIsRefusedWithItsHint(t *testing.T) {
	for alias, name := range keyAliases {
		want := `unknown key "` + alias + `": did you mean "` + name + `"?`
		if got := keyProblem(alias); got != want {
			t.Errorf("keyProblem(%q) = %q, want %q", alias, got, want)
		}
		if !slices.Contains(playwrightKeys, name) {
			t.Errorf("alias %q points at %q, which is not a listed key", alias, name)
		}
	}
}

// The combo cases follow the driver's own split() (playwright-core 1.62.1).
func TestKeyProblem_comboGrammar(t *testing.T) {
	tests := []struct {
		key   string
		valid bool
	}{
		{"a", true},
		{"A", true},
		{"1", true},
		{" ", true},
		{"+", true}, // the key itself
		{"-", true},
		{"ą", true}, // one character is always accepted here
		{"Control+a", true},
		{"ControlOrMeta+a", true},
		{"Control+Shift+ArrowLeft", true},
		{"Control++", true}, // Control, then "+"
		{"Shift", true},     // a lone modifier presses and releases
		{"Shift+Tab", true},
		{"control+a", false},
		{"Control+", false}, // empty last token
		{"++", false},       // "+", then an empty token
		{"+a", false},       // "+a" is one token and not a key
		{"Control+Foo", false},
		{"Foo", false},
		{"Ctrl", false},
		{"Down", false},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			if got := keyProblem(tt.key) == ""; got != tt.valid {
				t.Errorf("keyProblem(%q) = %q, valid = %v, want %v", tt.key, keyProblem(tt.key), got, tt.valid)
			}
		})
	}
}

func TestKeyProblem_hintFixesEveryBadToken(t *testing.T) {
	tests := []struct{ key, want string }{
		{"Ctrl+Down", `did you mean "Control+ArrowDown"?`},
		{"Shift+Tab+enter", `did you mean "Shift+Tab+Enter"?`},
		{"Ctrl+Foo", keyGeneric}, // one token has no hint: no half-guess
		{"Control+", keyGeneric},
	}
	for _, tt := range tests {
		if got := keyProblem(tt.key); !strings.Contains(got, tt.want) {
			t.Errorf("keyProblem(%q) = %q, want it to contain %q", tt.key, got, tt.want)
		}
	}
}

func TestSplitKey(t *testing.T) {
	tests := []struct {
		key  string
		want []string
	}{
		{"a", []string{"a"}},
		{"+", []string{"+"}},
		{"Control+a", []string{"Control", "a"}},
		{"Control++", []string{"Control", "+"}},
		{"Control+", []string{"Control", ""}},
		{"++", []string{"+", ""}},
	}
	for _, tt := range tests {
		got := splitKey(tt.key)
		if strings.Join(got, "|") != strings.Join(tt.want, "|") || len(got) != len(tt.want) {
			t.Errorf("splitKey(%q) = %q, want %q", tt.key, got, tt.want)
		}
	}
}
