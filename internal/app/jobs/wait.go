package jobs

import (
	"context"
	"time"
)

// pollEvery is how often WaitTerminal reads the job row: one indexed row, so a
// poll is cheap, and the only waiter is one tool call (decision D3).
const pollEvery = 250 * time.Millisecond

// Reader is the one Store method a waiter needs.
type Reader interface {
	Get(ctx context.Context, id string) (Job, error)
}

// WaitTerminal returns job id once it has ended (succeeded, failed or
// cancelled), or as it stands when timeout passes first: a job still queued
// or running at the timeout is returned, not an error (wait_for_render, FR-A).
// An unknown id is ErrNotFound; a cancelled ctx returns ctx.Err().
func WaitTerminal(ctx context.Context, s Reader, id string, timeout time.Duration) (Job, error) {
	return waitTerminal(ctx, s, id, timeout, pollEvery)
}

func waitTerminal(ctx context.Context, s Reader, id string, timeout, every time.Duration) (Job, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		j, err := s.Get(ctx, id)
		if err != nil || j.Status.Terminal() {
			return j, err
		}
		select {
		case <-ctx.Done():
			return Job{}, ctx.Err()
		case <-deadline.C:
			return s.Get(ctx, id)
		case <-tick.C:
		}
	}
}
