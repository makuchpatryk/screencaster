package script

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidName(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{"invite-user", true},
		{"a", true},
		{"0-9", true},
		{strings.Repeat("a", 64), true},
		{"", false},
		{strings.Repeat("a", 65), false},
		{"Bad_Name", false},
		{"Upper", false},
		{"a/b", false},
		{"..", false},
		{"a b", false},
		{"a\n", false},
	}
	for _, tt := range tests {
		if got := ValidName(tt.name); got != tt.want {
			t.Errorf("ValidName(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// NamePattern and the schema's name.pattern are one rule written twice (the
// schema is JSON); this keeps them from drifting apart.
func TestNamePattern_equalsTheSchemasNamePattern(t *testing.T) {
	var doc struct {
		Properties struct {
			Name struct {
				Pattern string `json:"pattern"`
			} `json:"name"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(SchemaJSON(), &doc); err != nil {
		t.Fatal(err)
	}
	if got := doc.Properties.Name.Pattern; got != NamePattern {
		t.Errorf("schema name.pattern = %q, NamePattern = %q", got, NamePattern)
	}
}
