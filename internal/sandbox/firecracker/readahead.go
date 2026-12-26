package firecracker

import (
	"cmp"
	"slices"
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
