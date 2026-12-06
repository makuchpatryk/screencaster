package mcpserver

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"screencaster/internal/app/renderer"
	"screencaster/internal/domain/script"
)

// specTemplate is the empty plan create_plan writes; {{name}} is replaced. The
// server never reads the file back (FR-023, decision 95).
//
//go:embed spec_template.md
var specTemplate string

// The plan sits in specs/ inside the task folder, named like the schema:
// specs/<name>.md.
const specDir = "specs"

type planIn struct {
	Name string `json:"name" jsonschema:"task name: lowercase letters, digits and hyphens; the demo's folder and name"`
}

type planOut struct {
	Path   string `json:"path"`   // relative to the project directory, slash-separated
	Status string `json:"status"` // always "draft"
}

// createPlan writes the empty plan of a new demo to
// .screencaster/<name>/specs/<name>.md. It refuses, writing nothing, when the
// task folder exists at all, so no existing file is touched (BR-006).
func (h handlers) createPlan(_ context.Context, _ *mcp.CallToolRequest, in planIn) (*mcp.CallToolResult, planOut, error) {
	// The name is LLM-written, so it is not trusted (decision 58): the pattern
	// blocks separators and "..", the path check below blocks a symlinked parent.
	if !script.ValidName(in.Name) {
		return nil, planOut{}, fmt.Errorf("name must match %s: %s", script.NamePattern, in.Name)
	}
	if renderer.IsReservedTask(in.Name) {
		return nil, planOut{}, fmt.Errorf("task folder name is reserved: %s", in.Name)
	}
	taskRel := filepath.Join(stateDir, in.Name)
	dir, err := renderer.PathInside(h.Files, h.WorkDir, "name", taskRel)
	if err != nil {
		return nil, planOut{}, err
	}

	planRel := filepath.Join(taskRel, specDir, in.Name+".md")
	_, err = h.Files.Lstat(dir)
	switch {
	case err == nil:
		msg := fmt.Sprintf("task folder already exists: %s/", filepath.ToSlash(taskRel))
		if _, err := h.Files.Lstat(filepath.Join(h.WorkDir, planRel)); err == nil {
			msg += fmt.Sprintf("; its plan is %s: read it and continue from it", filepath.ToSlash(planRel))
		}
		return nil, planOut{}, errors.New(msg)
	case !errors.Is(err, fs.ErrNotExist):
		return nil, planOut{}, err
	}

	// 0700 like .screencaster itself (decision 85); the parent is never chmod-ed.
	if err := h.Files.MkdirAll(filepath.Join(dir, specDir), 0o700); err != nil {
		return nil, planOut{}, err
	}
	file := filepath.Join(dir, specDir, in.Name+".md")
	w, err := h.Files.CreateExcl(file)
	if err != nil {
		return nil, planOut{}, err
	}
	_, err = w.Write([]byte(strings.ReplaceAll(specTemplate, "{{name}}", in.Name)))
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		// No half-written plan is left behind (BR-004 spirit).
		_ = h.Files.Remove(file)
		return nil, planOut{}, err
	}
	return nil, planOut{Path: filepath.ToSlash(planRel), Status: "draft"}, nil
}
