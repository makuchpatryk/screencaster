package mcpserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FR-023: the template with the name, Status: draft and every section.
func TestCreatePlan_writesTheTemplate(t *testing.T) {
	e := newEnv(t)

	out := decode[planOut](t, e.call(t, "create_plan", map[string]any{"name": "invite-user"}))
	if want := (planOut{Path: ".screencaster/invite-user/specs/invite-user.md", Status: "draft"}); out != want {
		t.Fatalf("create_plan = %+v, want %+v", out, want)
	}

	got, err := os.ReadFile(filepath.Join(e.work, filepath.FromSlash(out.Path)))
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.ReplaceAll(specTemplate, "{{name}}", "invite-user"); string(got) != want {
		t.Errorf("plan file differs from the template with the name filled in:\n%s", got)
	}
	for _, want := range []string{
		"# invite-user — demo plan", "\nStatus: draft\n",
		"## Title", "## Audience", "## Length", "## App", "## Languages and voices", "## Audio and subtitles",
		"## Start and end cards", "## Helpers", "## Show and avoid", "## Scenes",
		"Never write cookies, localStorage, tokens or a storageState here",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("plan file lacks %q", want)
		}
	}
	if strings.Contains(string(got), "{{name}}") {
		t.Error("plan file still has the {{name}} placeholder")
	}

	// Decision 85: the task folder and specs/ are private like .screencaster.
	for _, d := range []string{"invite-user", "invite-user/specs"} {
		fi, err := os.Stat(filepath.Join(e.work, ".screencaster", d))
		if err != nil {
			t.Fatal(err)
		}
		if perm := fi.Mode().Perm(); perm&0o077 != 0 {
			t.Errorf(".screencaster/%s mode = %o, want no group or other access", d, perm)
		}
	}
}

// BR-006, FR-023: every refusal is a tool error and writes nothing.
func TestCreatePlan_refusalsWriteNothing(t *testing.T) {
	long := strings.Repeat("a", 65)
	tests := []struct {
		name, input, want string
		setup             func(e *env)
		check             func(t *testing.T, e *env) // what must still be true
	}{
		{name: "empty name", input: "", want: "name must match ^[a-z0-9-]{1,64}$: "},
		{name: "uppercase and underscore", input: "Bad_Name", want: "name must match ^[a-z0-9-]{1,64}$: Bad_Name"},
		{name: "too long", input: long, want: "name must match ^[a-z0-9-]{1,64}$: " + long},
		{name: "path separator", input: "a/b", want: "name must match ^[a-z0-9-]{1,64}$: a/b"},
		{name: "parent", input: "..", want: "name must match ^[a-z0-9-]{1,64}$: .."},
		{name: "tmp is reserved", input: "tmp", want: "task folder name is reserved: tmp"},
		{name: "helpers is reserved", input: "helpers", want: "task folder name is reserved: helpers"},
		{name: "manual is reserved", input: "manual", want: "task folder name is reserved: manual"},
		{
			name: "folder without a plan", input: "demo-one", want: "task folder already exists: .screencaster/demo-one/",
			setup: func(e *env) { e.writeFile(".screencaster/demo-one/schema/demo-one.yaml", validScript) },
			check: func(t *testing.T, e *env) {
				if _, err := os.Stat(filepath.Join(e.work, ".screencaster/demo-one/specs")); err == nil {
					t.Error("specs/ was created in the existing folder")
				}
			},
		},
		{
			name: "folder with a plan names it", input: "demo-one",
			want:  "task folder already exists: .screencaster/demo-one/; its plan is .screencaster/demo-one/specs/demo-one.md: read it and continue from it",
			setup: func(e *env) { e.writeFile(".screencaster/demo-one/specs/demo-one.md", "my own notes\n") },
			check: func(t *testing.T, e *env) {
				got, err := os.ReadFile(filepath.Join(e.work, ".screencaster/demo-one/specs/demo-one.md"))
				if err != nil || string(got) != "my own notes\n" {
					t.Errorf("existing plan = %q, %v; want it unchanged", got, err)
				}
			},
		},
		{
			name: "folder is a symlink to outside", input: "linked",
			want: "name must stay inside the working directory: .screencaster/linked",
			setup: func(e *env) {
				if err := os.Symlink(t.TempDir(), filepath.Join(e.work, ".screencaster", "linked")); err != nil {
					t.Fatal(err)
				}
			},
			check: func(t *testing.T, e *env) {
				target, err := os.Readlink(filepath.Join(e.work, ".screencaster", "linked"))
				if err != nil {
					t.Fatal(err)
				}
				if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
					t.Errorf("symlink target = %v, %v; want it empty", entries, err)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			if tt.setup != nil {
				tt.setup(e)
			}

			res := e.call(t, "create_plan", map[string]any{"name": tt.input})
			if !res.IsError || text(res) != tt.want {
				t.Errorf("create_plan(%q) = error %v, %q; want error %q", tt.input, res.IsError, text(res), tt.want)
			}
			if tt.check != nil {
				tt.check(t, e)
			}
		})
	}
}

// A refused name leaves no task folder, so the same call can be retried.
func TestCreatePlan_refusedNameLeavesNoFolder(t *testing.T) {
	e := newEnv(t)
	for _, name := range []string{"Bad_Name", "tmp"} {
		if res := e.call(t, "create_plan", map[string]any{"name": name}); !res.IsError {
			t.Fatalf("create_plan(%q) succeeded, want a tool error", name)
		}
	}
	entries, err := os.ReadDir(filepath.Join(e.work, ".screencaster"))
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range entries {
		if en.IsDir() {
			t.Errorf(".screencaster/%s was created by a refused call", en.Name())
		}
	}
}

// The second call with the same name is the folder-exists refusal naming the
// plan the first call made, which is how the prompt continues from it.
func TestCreatePlan_secondCallNamesTheFirstPlan(t *testing.T) {
	e := newEnv(t)
	decode[planOut](t, e.call(t, "create_plan", map[string]any{"name": "demo-two"}))

	res := e.call(t, "create_plan", map[string]any{"name": "demo-two"})
	want := "task folder already exists: .screencaster/demo-two/; its plan is .screencaster/demo-two/specs/demo-two.md: read it and continue from it"
	if !res.IsError || text(res) != want {
		t.Errorf("second create_plan = error %v, %q; want error %q", res.IsError, text(res), want)
	}
}
