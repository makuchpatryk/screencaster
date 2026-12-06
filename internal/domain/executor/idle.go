package executor

import (
	"crypto/sha256"
	"time"
)

// quiet tracks how long the viewport has stayed byte-identical: the rule of
// wait {idle} (decision 101). Frames are compared by hash, with no tolerance,
// so one changing pixel keeps the page busy, which is what "no pixel change"
// says. It is pure: the caller brings the clock.
type quiet struct {
	last    [sha256.Size]byte
	seen    bool
	changed time.Duration // when the frame last differed (the first frame counts)
}

// observe records the frame seen at time at (since the wait began) and returns
// how long the viewport has been unchanged by then. The first frame starts the
// count at zero, so a page that is already still waits the full quiet time.
func (q *quiet) observe(at time.Duration, frame []byte) time.Duration {
	sum := sha256.Sum256(frame)
	if !q.seen || sum != q.last {
		q.seen, q.last, q.changed = true, sum, at
	}
	return at - q.changed
}
