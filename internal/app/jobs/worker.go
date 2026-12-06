package jobs

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"screencaster/internal/app/renderer"
	"screencaster/internal/domain/failure"
)

// errNoSnapshot fails a job that has no stored script to render.
var errNoSnapshot = errors.New("job has no script snapshot")

// RenderFunc does the work for one job. It renders job.Script, the YAML as
// validated at submit time, never the file as it is now.
type RenderFunc func(ctx context.Context, job Job) ([]renderer.Output, error)

// AcquireFunc takes the cross-process render lock and returns its release
// (ARCHITECTURE §6.3).
type AcquireFunc func(ctx context.Context) (release func(), err error)

// Worker renders queued jobs one at a time, oldest first (BR-008, FR-014).
// It is the only long-lived goroutine of the MCP server (ARCHITECTURE §6.2).
type Worker struct {
	store   Store
	render  RenderFunc
	acquire AcquireFunc
	wake    chan struct{}

	// active is the job the worker holds now (waiting for the lock or
	// rendering), so Cancel can reach it. Plumbing for cancel_render, not a
	// second worker (ARCHITECTURE §6.2).
	mu     sync.Mutex
	active map[string]*activeJob
}

// activeJob is how Cancel stops a job and learns that the worker is done with
// it: cancel ends the job's context, done closes after the render lock is
// released.
type activeJob struct {
	cancel context.CancelCauseFunc
	done   chan struct{}
}

// cancelWait bounds how long Cancel waits for a running job to end.
const cancelWait = 10 * time.Second

// NewWorker returns a worker that renders the jobs of store with render,
// each under the lock acquire takes. Call Run in one goroutine.
func NewWorker(store Store, render RenderFunc, acquire AcquireFunc) *Worker {
	return &Worker{store: store, render: render, acquire: acquire, wake: make(chan struct{}, 1), active: map[string]*activeJob{}}
}

// Notify tells the worker a job was inserted. It never blocks: a pending wake
// already covers every job inserted before the worker looks.
func (w *Worker) Notify() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run drains the queue, then sleeps until Notify, until ctx ends. A job waits
// for the render lock while still queued. When ctx ends mid-render the job
// stays running, so the next start reports it as interrupted (ARCHITECTURE
// §6.4).
func (w *Worker) Run(ctx context.Context) {
	for {
		w.drain(ctx)
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		}
	}
}

func (w *Worker) drain(ctx context.Context) {
	for ctx.Err() == nil {
		job, err := w.store.Next(ctx)
		if errors.Is(err, ErrEmpty) {
			return
		}
		if err != nil {
			slog.Error("dequeue", "err", err)
			return
		}
		if !w.runOne(ctx, job) {
			return
		}
	}
}

// runOne renders job and stores the result. It returns false when the worker
// should stop looping (ctx ended, or the store is failing).
//
// The job gets its own context, registered before the lock wait, so Cancel
// reaches a job that is still waiting for the lock as well as a rendering one.
// Only this function writes a running job's terminal status, so a render that
// finished before the cancel landed stays succeeded (decision D2).
func (w *Worker) runOne(ctx context.Context, job Job) bool {
	jobCtx, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	w.mu.Lock()
	w.active[job.ID] = &activeJob{cancel: cancel, done: done}
	w.mu.Unlock()
	defer func() { // runs after release below: a Cancel that saw done sees a free lock
		w.mu.Lock()
		delete(w.active, job.ID)
		w.mu.Unlock()
		close(done)
		cancel(nil)
	}()

	release, err := w.acquire(jobCtx)
	if err != nil {
		if ctx.Err() == nil && wasCancelled(jobCtx) {
			return true // cancelled in the queue while waiting for the lock
		}
		if ctx.Err() == nil {
			slog.Error("acquire render lock", "job", job.ID, "err", err)
		}
		return false
	}
	defer release()

	err = w.store.Start(ctx, job.ID)
	if errors.Is(err, ErrNotQueued) {
		return true // cancelled between Next and Start
	}
	if err != nil {
		slog.Error("start job", "job", job.ID, "err", err)
		return false
	}
	var outs []renderer.Output
	if job.Script == nil {
		// Only a row from before the snapshot column has none (ARCHITECTURE §10).
		err = errNoSnapshot
	} else {
		outs, err = w.render(jobCtx, job)
	}
	if ctx.Err() != nil {
		return false // shutdown: leave the job running for recovery
	}
	if err != nil && wasCancelled(jobCtx) {
		if _, err := w.store.MarkCancelled(ctx, job.ID); err != nil {
			slog.Error("cancel job", "job", job.ID, "err", err)
			return false
		}
		return true
	}
	if err := w.store.Finish(ctx, job.ID, outs, asFailure(err)); err != nil {
		slog.Error("finish job", "job", job.ID, "err", err)
		return false
	}
	return true
}

// wasCancelled reports whether Cancel, not a shutdown, ended the job context.
func wasCancelled(jobCtx context.Context) bool {
	return errors.Is(context.Cause(jobCtx), ErrCancelled)
}

// signal ends the context of the active job id and returns its done channel;
// nil when the worker does not hold that job.
func (w *Worker) signal(id string) <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	a, ok := w.active[id]
	if !ok {
		return nil
	}
	a.cancel(ErrCancelled)
	return a.done
}

// Cancel stops job id and returns it as stored afterwards (cancel_render,
// FR-B). A queued job becomes cancelled and is never started; a running one has
// its browser and tools stopped, and Cancel returns once the worker has let go
// of the render lock, or after cancelWait. A cancelled job is returned as is
// (cancelling twice is harmless); a succeeded or failed job is a
// *FinishedError. An unknown id is ErrNotFound.
func (w *Worker) Cancel(ctx context.Context, id string) (Job, error) {
	// A few rounds: a job can leave queued between the read and the write.
	for range 3 {
		j, err := w.store.Get(ctx, id)
		if err != nil {
			return Job{}, err
		}
		switch j.Status {
		case Cancelled:
			return j, nil
		case Succeeded, Failed:
			return j, &FinishedError{Status: j.Status}
		case Queued:
			ok, err := w.store.CancelQueued(ctx, id)
			if err != nil {
				return Job{}, err
			}
			if !ok {
				continue
			}
			w.signal(id) // ends a lock wait; the worker then skips the job
			return w.store.Get(ctx, id)
		}
		// Running: the worker writes the terminal status.
		if done := w.signal(id); done != nil {
			wait, stop := context.WithTimeout(ctx, cancelWait)
			select {
			case <-done:
			case <-wait.Done():
			}
			stop()
		}
		return w.store.Get(ctx, id)
	}
	return w.store.Get(ctx, id)
}

// asFailure maps a render error to the one stored shape (ARCHITECTURE §9);
// nil stays nil.
func asFailure(err error) *failure.Failure {
	if err == nil {
		return nil
	}
	var f *failure.Failure
	if errors.As(err, &f) {
		return f
	}
	return &failure.Failure{Message: err.Error()}
}
