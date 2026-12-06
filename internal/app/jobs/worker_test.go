package jobs

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"screencaster/internal/app/renderer"
	"screencaster/internal/domain/failure"
)

// fakeStore is the job table in memory, FIFO by insertion like the real one.
type fakeStore struct {
	mu   sync.Mutex
	jobs []*Job
}

func openStore(*testing.T) *fakeStore { return &fakeStore{} }

func insert(_ *testing.T, s *fakeStore, ids ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		s.jobs = append(s.jobs, &Job{ID: id, Script: []byte("name: " + id + "\n"), Status: Queued})
	}
}

// job returns the stored job; tests change it only while no worker runs it.
func (s *fakeStore) job(id string) *Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

func (s *fakeStore) Next(ctx context.Context) (Job, error) {
	if err := ctx.Err(); err != nil {
		return Job{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.Status == Queued {
			return *j, nil
		}
	}
	return Job{}, ErrEmpty
}

func (s *fakeStore) Start(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.ID == id {
			if j.Status != Queued {
				return ErrNotQueued
			}
			j.Status = Running
		}
	}
	return nil
}

func (s *fakeStore) Get(_ context.Context, id string) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.ID == id {
			return *j, nil
		}
	}
	return Job{}, ErrNotFound
}

func (s *fakeStore) move(id string, from, to Status) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.ID == id && j.Status == from {
			j.Status = to
			j.Script = nil
			return true
		}
	}
	return false
}

func (s *fakeStore) CancelQueued(_ context.Context, id string) (bool, error) {
	return s.move(id, Queued, Cancelled), nil
}

func (s *fakeStore) MarkCancelled(_ context.Context, id string) (bool, error) {
	return s.move(id, Running, Cancelled), nil
}

func (s *fakeStore) Finish(_ context.Context, id string, outs []renderer.Output, f *failure.Failure) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.ID == id && j.Status == Running {
			j.Status, j.Outputs, j.Error = Succeeded, outs, f
			if f != nil {
				j.Status = Failed
			}
		}
	}
	return nil
}

// waitFor polls cond for up to two seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func statusOf(t *testing.T, s *fakeStore, id string) Status {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.ID == id {
			return j.Status
		}
	}
	t.Fatalf("no job %s", id)
	return ""
}

func runWorker(t *testing.T, s *fakeStore, render RenderFunc, acquire AcquireFunc) *Worker {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w := NewWorker(s, render, acquire)
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return w
}

// FR-014 AC2: a held render lock keeps the job queued.
func TestWorker_jobStaysQueuedWhileLockHeld(t *testing.T) {
	s := openStore(t)
	insert(t, s, "a")

	lockFree := make(chan struct{})
	acquiring := make(chan struct{}, 1)
	var rendered sync.WaitGroup
	rendered.Add(1)
	acquire := func(ctx context.Context) (func(), error) {
		acquiring <- struct{}{}
		select {
		case <-lockFree:
			return func() {}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	render := func(context.Context, Job) ([]renderer.Output, error) {
		defer rendered.Done()
		return []renderer.Output{{Lang: "en"}}, nil
	}
	w := runWorker(t, s, render, acquire)
	w.Notify()

	<-acquiring // the worker is waiting on the lock
	time.Sleep(50 * time.Millisecond)
	if got := statusOf(t, s, "a"); got != Queued {
		t.Fatalf("status while lock held = %s, want queued", got)
	}

	close(lockFree)
	rendered.Wait()
	waitFor(t, "job succeeded", func() bool { return statusOf(t, s, "a") == Succeeded })
}

// BR-008 / FR-014 AC1: strictly one at a time, in submission order.
func TestWorker_oneAtATime(t *testing.T) {
	s := openStore(t)
	insert(t, s, "a", "b", "c")

	var (
		mu      sync.Mutex
		active  int
		maxSeen int
		order   []string
	)
	render := func(_ context.Context, j Job) ([]renderer.Output, error) {
		mu.Lock()
		active++
		maxSeen = max(maxSeen, active)
		order = append(order, j.ID)
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
		if j.ID == "b" {
			return nil, &failure.Failure{Message: "boom"}
		}
		return []renderer.Output{{Lang: "en", Path: j.ID}}, nil
	}
	w := runWorker(t, s, render, func(context.Context) (func(), error) { return func() {}, nil })
	w.Notify()

	waitFor(t, "all jobs finished", func() bool {
		return statusOf(t, s, "a") == Succeeded && statusOf(t, s, "b") == Failed && statusOf(t, s, "c") == Succeeded
	})
	mu.Lock()
	defer mu.Unlock()
	if maxSeen != 1 {
		t.Errorf("concurrent renders = %d, want 1", maxSeen)
	}
	if want := []string{"a", "b", "c"}; !slices.Equal(order, want) {
		t.Errorf("render order = %v, want %v", order, want)
	}
}

func TestWorker_plainErrorBecomesFailureMessage(t *testing.T) {
	s := openStore(t)
	insert(t, s, "a")
	w := runWorker(t, s,
		func(context.Context, Job) ([]renderer.Output, error) { return nil, errors.New("script not found: x") },
		func(context.Context) (func(), error) { return func() {}, nil })
	w.Notify()

	waitFor(t, "job failed", func() bool { return statusOf(t, s, "a") == Failed })
	if j := s.job("a"); j.Error == nil || j.Error.Message != "script not found: x" {
		t.Errorf("error = %+v", j.Error)
	}
}

// ARCHITECTURE §6.4: shutdown leaves the job running; recovery reports it.
func TestWorker_shutdownLeavesJobRunning(t *testing.T) {
	s := openStore(t)
	insert(t, s, "a")
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	render := func(ctx context.Context, _ Job) ([]renderer.Output, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	w := NewWorker(s, render, func(context.Context) (func(), error) { return func() {}, nil })
	done := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(done)
	}()
	w.Notify()
	<-started
	cancel()
	<-done

	if got := statusOf(t, s, "a"); got != Running {
		t.Errorf("status after shutdown = %s, want running", got)
	}
}

func TestWorker_drainsJobsQueuedBeforeStart(t *testing.T) {
	s := openStore(t)
	insert(t, s, "a") // inserted before any Notify
	runWorker(t, s,
		func(context.Context, Job) ([]renderer.Output, error) { return nil, nil },
		func(context.Context) (func(), error) { return func() {}, nil })

	waitFor(t, "job succeeded", func() bool { return statusOf(t, s, "a") == Succeeded })
}

func TestWorker_jobWithoutSnapshotFails(t *testing.T) {
	s := openStore(t)
	insert(t, s, "a")
	s.job("a").Script = nil // a row from before the snapshot column
	var rendered atomic.Bool
	w := runWorker(t, s,
		func(context.Context, Job) ([]renderer.Output, error) { rendered.Store(true); return nil, nil },
		func(context.Context) (func(), error) { return func() {}, nil })
	w.Notify()

	waitFor(t, "job failed", func() bool { return statusOf(t, s, "a") == Failed })
	if j := s.job("a"); j.Error == nil || j.Error.Message != "job has no script snapshot" {
		t.Errorf("error = %+v", j.Error)
	}
	if rendered.Load() {
		t.Error("a job without a snapshot was rendered")
	}
}

// lockFake is the render lock: acquire fails while held, release frees it.
type lockFake struct {
	mu   sync.Mutex
	held bool
}

func (l *lockFake) acquire(context.Context) (func(), error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.held = true
	return func() { l.mu.Lock(); l.held = false; l.mu.Unlock() }, nil
}

func (l *lockFake) isHeld() bool { l.mu.Lock(); defer l.mu.Unlock(); return l.held }

// Decision D1/D2: cancelling a running job stops its render, frees the lock and
// lets the next queued job run.
func TestWorker_cancelRunningJobFreesLockAndQueueContinues(t *testing.T) {
	s := openStore(t)
	insert(t, s, "a", "b")
	lk := &lockFake{}
	started := make(chan struct{})
	render := func(ctx context.Context, j Job) ([]renderer.Output, error) {
		if j.ID == "a" {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return []renderer.Output{{Lang: "en"}}, nil
	}
	w := runWorker(t, s, render, lk.acquire)
	w.Notify()
	<-started

	got, err := w.Cancel(context.Background(), "a")
	if err != nil || got.Status != Cancelled {
		t.Fatalf("Cancel = %+v, %v; want cancelled", got, err)
	}
	waitFor(t, "b succeeded", func() bool { return statusOf(t, s, "b") == Succeeded })
	waitFor(t, "lock released", func() bool { return !lk.isHeld() })
	if j := s.job("a"); j.Outputs != nil || j.Error != nil {
		t.Errorf("cancelled job has outputs or error: %+v", j)
	}
}

// A queued job is removed and never rendered; the next one runs.
func TestWorker_cancelQueuedJobNeverRenders(t *testing.T) {
	s := openStore(t)
	insert(t, s, "a", "b")
	var mu sync.Mutex
	var rendered []string
	release := make(chan struct{})
	render := func(ctx context.Context, j Job) ([]renderer.Output, error) {
		mu.Lock()
		rendered = append(rendered, j.ID)
		mu.Unlock()
		if j.ID == "a" {
			<-release
		}
		return nil, nil
	}
	w := runWorker(t, s, render, (&lockFake{}).acquire)
	insert(t, s, "c")
	w.Notify()
	waitFor(t, "a running", func() bool { return statusOf(t, s, "a") == Running })

	got, err := w.Cancel(context.Background(), "b")
	if err != nil || got.Status != Cancelled {
		t.Fatalf("Cancel(b) = %+v, %v", got, err)
	}
	close(release)
	waitFor(t, "c succeeded", func() bool { return statusOf(t, s, "c") == Succeeded })
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(rendered, []string{"a", "c"}) {
		t.Errorf("rendered = %v, want [a c]", rendered)
	}
}

// A job cancelled while the worker waits for the lock never starts, and the
// wait ends at once.
func TestWorker_cancelWhileWaitingForLock(t *testing.T) {
	s := openStore(t)
	insert(t, s, "a", "b")
	acquiring := make(chan struct{}, 2)
	acquire := func(ctx context.Context) (func(), error) {
		acquiring <- struct{}{}
		// "a" waits for the lock forever; a later job gets it.
		if statusOf(t, s, "a") == Queued {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return func() {}, nil
	}
	var rendered atomic.Int32
	w := runWorker(t, s, func(context.Context, Job) ([]renderer.Output, error) {
		rendered.Add(1)
		return nil, nil
	}, acquire)
	w.Notify()
	<-acquiring

	if got, err := w.Cancel(context.Background(), "a"); err != nil || got.Status != Cancelled {
		t.Fatalf("Cancel = %+v, %v", got, err)
	}
	waitFor(t, "b succeeded", func() bool { return statusOf(t, s, "b") == Succeeded })
	if got := rendered.Load(); got != 1 {
		t.Errorf("renders = %d, want 1 (b only)", got)
	}
	if got := statusOf(t, s, "a"); got != Cancelled {
		t.Errorf("a = %s, want cancelled", got)
	}
}

// A job cancelled between Next and Start: Start says ErrNotQueued, the worker
// skips it and goes on.
func TestWorker_skipsJobCancelledBeforeStart(t *testing.T) {
	s := openStore(t)
	insert(t, s, "a", "b")
	var rendered atomic.Int32
	acquire := func(context.Context) (func(), error) {
		s.move("a", Queued, Cancelled) // lands after Next, before Start
		return func() {}, nil
	}
	w := runWorker(t, s, func(context.Context, Job) ([]renderer.Output, error) {
		rendered.Add(1)
		return nil, nil
	}, acquire)
	w.Notify()

	waitFor(t, "b succeeded", func() bool { return statusOf(t, s, "b") == Succeeded })
	if got := rendered.Load(); got != 1 {
		t.Errorf("renders = %d, want 1", got)
	}
}

// BR-001 / D2: a render that finished before the cancel landed stays succeeded.
func TestWorker_renderThatSucceedsAfterCancelStaysSucceeded(t *testing.T) {
	s := openStore(t)
	insert(t, s, "a")
	started, proceed := make(chan struct{}), make(chan struct{})
	render := func(context.Context, Job) ([]renderer.Output, error) {
		close(started)
		<-proceed // ignores ctx, like a publish that is already moving files
		return []renderer.Output{{Lang: "en", Path: "p"}}, nil
	}
	w := runWorker(t, s, render, (&lockFake{}).acquire)
	w.Notify()
	<-started

	done := make(chan Job)
	go func() {
		j, _ := w.Cancel(context.Background(), "a")
		done <- j
	}()
	time.Sleep(30 * time.Millisecond) // Cancel has signalled and is waiting
	close(proceed)
	if j := <-done; j.Status != Succeeded {
		t.Errorf("status = %s, want succeeded", j.Status)
	}
}

func TestWorker_cancelFinishedAndUnknownJobs(t *testing.T) {
	s := openStore(t)
	insert(t, s, "ok", "bad", "gone")
	w := runWorker(t, s, func(_ context.Context, j Job) ([]renderer.Output, error) {
		if j.ID == "bad" {
			return nil, errors.New("boom")
		}
		return nil, nil
	}, (&lockFake{}).acquire)
	w.Notify()
	waitFor(t, "done", func() bool { return statusOf(t, s, "gone") == Succeeded })

	var fin *FinishedError
	if _, err := w.Cancel(context.Background(), "ok"); !errors.As(err, &fin) || fin.Error() != "job already finished: succeeded" {
		t.Errorf("Cancel(ok) = %v", err)
	}
	if _, err := w.Cancel(context.Background(), "bad"); !errors.As(err, &fin) || fin.Status != Failed {
		t.Errorf("Cancel(bad) = %v", err)
	}
	if _, err := w.Cancel(context.Background(), "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Cancel(nope) = %v, want ErrNotFound", err)
	}
	s.move("gone", Succeeded, Cancelled)
	if j, err := w.Cancel(context.Background(), "gone"); err != nil || j.Status != Cancelled {
		t.Errorf("Cancel(cancelled) = %+v, %v; want idempotent", j, err)
	}
}

func TestWaitTerminal(t *testing.T) {
	s := openStore(t)
	insert(t, s, "a")
	ctx := context.Background()

	// Not terminal at the timeout: the current status, no error.
	j, err := waitTerminal(ctx, s, "a", 30*time.Millisecond, 5*time.Millisecond)
	if err != nil || j.Status != Queued {
		t.Fatalf("timeout: %+v, %v", j, err)
	}
	// Ends while waiting.
	go func() { time.Sleep(20 * time.Millisecond); s.move("a", Queued, Cancelled) }()
	j, err = waitTerminal(ctx, s, "a", 2*time.Second, 5*time.Millisecond)
	if err != nil || j.Status != Cancelled {
		t.Fatalf("ends: %+v, %v", j, err)
	}
	if _, err := waitTerminal(ctx, s, "nope", time.Second, time.Millisecond); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown = %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	insert(t, s, "b")
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	if _, err := waitTerminal(cctx, s, "b", 5*time.Second, 5*time.Millisecond); !errors.Is(err, context.Canceled) {
		t.Errorf("ctx cancel = %v", err)
	}
}
