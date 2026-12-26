package firecracker

import (
	"cmp"
	"context"
	"slices"
	"sync"
)

// pageRange is a run of pages of a file: the first, and the one after the last.
type pageRange struct{ from, to int64 }

// mergePages sorts rs and joins the ranges no more than gap pages apart.
func mergePages(rs []pageRange, gap int64) []pageRange {
	rs = slices.Clone(rs)
	slices.SortFunc(rs, func(a, b pageRange) int { return cmp.Compare(a.from, b.from) })
	var out []pageRange
	for _, r := range rs {
		switch n := len(out); {
		case r.from >= r.to:
		case n > 0 && r.from <= out[n-1].to+gap:
			out[n-1].to = max(out[n-1].to, r.to)
		default:
			out = append(out, r)
		}
	}
	return out
}

// withoutPages is what of a is not in b. Both are merged (mergePages).
func withoutPages(a, b []pageRange) []pageRange {
	var out []pageRange
	for _, r := range a {
		for len(b) > 0 && b[0].to <= r.from {
			b = b[1:]
		}
		for _, c := range b {
			if c.from >= r.to {
				break
			}
			if c.from > r.from {
				out = append(out, pageRange{r.from, c.from})
			}
			r.from = c.to
		}
		if r.from < r.to {
			out = append(out, r)
		}
	}
	return out
}

// commonPages is what is in both a and b.
func commonPages(a, b []pageRange) []pageRange { return withoutPages(a, withoutPages(a, b)) }

func countPages(rs []pageRange) (n int64) {
	for _, r := range rs {
		n += r.to - r.from
	}
	return n
}

// trialPages are the pages of rs that trial n (trialShare to 1; 0: none) leaves
// out: every trialShare'th block, so that after all of them each page was left
// out once.
func trialPages(rs []pageRange, n int) []pageRange {
	if n <= 0 {
		return nil
	}
	var out []pageRange
	for _, r := range rs {
		for b := r.from / trialBlock; b*trialBlock < r.to; b++ {
			if b%trialShare == int64(n%trialShare) {
				out = append(out, pageRange{max(r.from, b*trialBlock), min(r.to, (b+1)*trialBlock)})
			}
		}
	}
	return out
}

const (
	trialShare = 8
	trialBlock = 4 << 20 / pageBytes
	pageBytes  = 4096
)

// turns lets one machine at a time read, the one with the least left first: a
// machine that misses little does not wait for one that misses a lot.
type turns struct {
	mu      sync.Mutex
	busy    bool
	waiting []*turn
}

type turn struct {
	left  int64
	ready chan struct{}
}

// take waits for the turn of a machine with left to read. False: ctx ended.
func (t *turns) take(ctx context.Context, left int64) bool {
	t.mu.Lock()
	if !t.busy {
		t.busy = true
		t.mu.Unlock()
		return true
	}
	return t.wait(ctx, left)
}

// pass lets those go first who have less than left to read, and returns when it
// is this machine's turn again. False: ctx ended, and it has no turn anymore.
func (t *turns) pass(ctx context.Context, left int64) bool {
	t.mu.Lock()
	if !slices.ContainsFunc(t.waiting, func(o *turn) bool { return o.left < left }) {
		t.mu.Unlock()
		return true
	}
	t.next()
	return t.wait(ctx, left)
}

// done ends a turn.
func (t *turns) done() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.next()
}

// wait queues up, with t.mu held, which it releases.
func (t *turns) wait(ctx context.Context, left int64) bool {
	me := &turn{left, make(chan struct{})}
	t.waiting = append(t.waiting, me)
	t.mu.Unlock()
	select {
	case <-me.ready:
		return true
	case <-ctx.Done():
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if i := slices.Index(t.waiting, me); i >= 0 {
		t.waiting = slices.Delete(t.waiting, i, i+1)
	} else {
		t.next() // its turn came meanwhile
	}
	return false
}

// next gives the turn to the one with the least left, with t.mu held.
func (t *turns) next() {
	if t.busy = len(t.waiting) > 0; !t.busy {
		return
	}
	first := slices.MinFunc(t.waiting, func(a, b *turn) int { return cmp.Compare(a.left, b.left) })
	t.waiting = slices.DeleteFunc(t.waiting, func(o *turn) bool { return o == first })
	close(first.ready)
}
