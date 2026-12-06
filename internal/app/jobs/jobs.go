// Package jobs is the MCP server's render queue as a use case: the job, its
// statuses and the single worker that renders one job at a time (FR-014,
// ARCHITECTURE §6.2, §10). The SQLite table behind it is an adapter
// (adapters/sqlite) reached through Store.
package jobs

import (
	"context"
	"errors"
	"time"

	"screencaster/internal/app/renderer"
	"screencaster/internal/domain/failure"
)

// Status is where a job is in its life (PRD §13). Nothing else compares status
// strings (CODE_QUALITY, DRY).
type Status string

const (
	Queued    Status = "queued"
	Running   Status = "running"
	Succeeded Status = "succeeded"
	Failed    Status = "failed"
	// Cancelled is terminal: cancel_render removed the job from the queue or
	// stopped it while it ran (decision D1).
	Cancelled Status = "cancelled"
)

// Terminal reports whether the job has ended: nothing changes its row again.
func (s Status) Terminal() bool {
	return s == Succeeded || s == Failed || s == Cancelled
}

// ErrEmpty means no job is queued.
var ErrEmpty = errors.New("no queued job")

// ErrNotFound means no job has the requested ID.
var ErrNotFound = errors.New("job not found")

// ErrNotQueued is what Store.Start returns for a job that is no longer queued:
// cancel_render removed it while the worker held it (decision D1).
var ErrNotQueued = errors.New("job is not queued")

// ErrCancelled is the context cause Worker.Cancel gives a job's context, so
// the worker can tell a cancel from a shutdown.
var ErrCancelled = errors.New("job cancelled")

// FinishedError is Worker.Cancel's answer for a job that already succeeded or
// failed: there is nothing left to stop.
type FinishedError struct{ Status Status }

func (e *FinishedError) Error() string { return "job already finished: " + string(e.Status) }

// NewJob is what a submit stores. Languages are the selection resolved at
// submit time (BR-002) and Script is the YAML as validated then; the worker
// renders exactly these.
type NewJob struct {
	ID         string
	ScriptPath string
	Script     []byte
	DemoName   string
	Languages  []string
	// Subtitles is the resolved on/off (FR-021), following the Languages
	// precedent: the worker's re-render replays this value, not a raw
	// override.
	Subtitles bool
	// Audio is the resolved on/off of the audio track (decision 103), stored
	// like Subtitles: the worker replays it as the override.
	Audio bool
}

// Job is a stored job. Position is set only for queued jobs.
type Job struct {
	ID         string
	ScriptPath string
	Script     []byte // nil for a row stored before the snapshot column
	DemoName   string
	Languages  []string
	Subtitles  bool
	Audio      bool
	Status     Status
	Position   int
	CreatedAt  time.Time
	StartedAt  *time.Time
	FinishedAt *time.Time
	Outputs    []renderer.Output
	Error      *failure.Failure
}

// Store is what the worker needs from the job table.
type Store interface {
	// Next returns the oldest queued job, or ErrEmpty.
	Next(ctx context.Context) (Job, error)
	// Get returns the job with id, or ErrNotFound.
	Get(ctx context.Context, id string) (Job, error)
	// Start marks the job running, or returns ErrNotQueued when it is not
	// queued any more.
	Start(ctx context.Context, id string) error
	// Finish stores the result of a running job: failed when f is not nil,
	// else succeeded. It changes nothing when the job is not running.
	Finish(ctx context.Context, id string, outs []renderer.Output, f *failure.Failure) error
	// CancelQueued turns a queued job into cancelled; false when the job was
	// not queued.
	CancelQueued(ctx context.Context, id string) (bool, error)
	// MarkCancelled turns a running job into cancelled; false when the job was
	// not running.
	MarkCancelled(ctx context.Context, id string) (bool, error)
}
