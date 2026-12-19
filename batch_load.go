package bbolt

import "time"

// Measure contended writer occupancy and completed calls over wall time. Counting
// calls per batch instead would reward increasing the delay by itself.
type batchLoad struct {
	since time.Time
	busy  time.Duration
	calls int
	wait  time.Duration
}

// delay is called once per new batch. Never extend a running timer.
func (l *batchLoad) delay(now time.Time, floor, ceiling time.Duration) time.Duration {
	const window = 250 * time.Millisecond
	elapsed := now.Sub(l.since)
	if l.since.IsZero() || elapsed >= 4*window {
		*l = batchLoad{since: now, wait: floor}
	} else if elapsed >= window {
		// A lone slow writer cannot benefit from waiting longer.
		rate := int64(l.calls) * int64(time.Second) / int64(elapsed)
		switch {
		case rate >= 32 && l.busy >= elapsed/2:
			l.wait += min(l.wait, ceiling-l.wait)
		case rate < 16 || l.busy < elapsed/4:
			l.wait /= 2
		}
		l.since, l.calls, l.busy = now, 0, 0
	}
	l.wait = min(ceiling, max(floor, l.wait))
	return l.wait
}
