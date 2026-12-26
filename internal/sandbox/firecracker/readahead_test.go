package firecracker

import (
	"math/rand/v2"
	"slices"
	"testing"
)

func pageSet(rs []pageRange) map[int64]bool {
	set := map[int64]bool{}
	for _, r := range rs {
		for p := r.from; p < r.to; p++ {
			set[p] = true
		}
	}
	return set
}

func randomRanges(r *rand.Rand) []pageRange {
	var rs []pageRange
	for range r.IntN(8) {
		from := r.Int64N(60)
		rs = append(rs, pageRange{from, from + r.Int64N(12)})
	}
	return rs
}

func TestPageRanges(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		a, b := randomRanges(r), randomRanges(r)
		ma, mb := mergePages(a, 0), mergePages(b, 0)
		in, inA, inB := pageSet(a), pageSet(ma), pageSet(mb)
		without, common := pageSet(withoutPages(ma, mb)), pageSet(commonPages(ma, mb))
		for p := range int64(80) {
			if in[p] != inA[p] || without[p] != (inA[p] && !inB[p]) || common[p] != (inA[p] && inB[p]) {
				t.Fatalf("page %d of %v and %v: merged %v, without %v, common %v", p, a, b, ma, withoutPages(ma, mb), commonPages(ma, mb))
			}
		}
		if int64(len(inA)) != countPages(ma) {
			t.Fatalf("counted %d pages in %v", countPages(ma), ma)
		}
	}
	if got := mergePages([]pageRange{{10, 12}, {0, 2}, {5, 5}, {4, 6}}, 2); !slices.Equal(got, []pageRange{{0, 6}, {10, 12}}) {
		t.Errorf("merged with a gap of 2: %v", got)
	}
}

func TestTrialsLeaveEachPageOutOnce(t *testing.T) {
	rs := []pageRange{{3, 40}, {trialBlock - 5, 3*trialBlock + 7}, {20 * trialBlock, 29 * trialBlock}}
	left := map[int64]int{}
	for n := trialShare; n > 0; n-- {
		for p := range pageSet(trialPages(rs, n)) {
			left[p]++
		}
	}
	for p := range pageSet(rs) {
		if left[p] != 1 {
			t.Fatalf("page %d was left out %d times", p, left[p])
		}
	}
	if int64(len(left)) != countPages(rs) {
		t.Errorf("%d pages were left out, of %d", len(left), countPages(rs))
	}
	if got := trialPages(rs, 0); got != nil {
		t.Errorf("left out without a trial: %v", got)
	}
}
