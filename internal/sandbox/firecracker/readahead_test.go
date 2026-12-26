package firecracker

import (
	"context"
	"math/rand/v2"
	"slices"
	"testing"
	"testing/synctest"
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

func TestTheMachineWithTheLeastLeftReadsFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var q turns
		var order []string
		q.take(t.Context(), 100)
		read := func(ctx context.Context, name string, left int64) {
			go func() {
				if q.take(ctx, left) {
					order = append(order, name)
					q.done()
				}
			}()
			synctest.Wait()
		}
		read(t.Context(), "large", 1000)
		read(t.Context(), "medium", 90)
		read(t.Context(), "small", 5)
		gone, stop := context.WithCancel(t.Context())
		read(gone, "stopped", 1)
		stop()
		synctest.Wait()

		// The holder lets the smaller ones go first, not the larger one.
		if !q.pass(t.Context(), 100) {
			t.Fatal("the holder lost its turn")
		}
		if want := []string{"small", "medium"}; !slices.Equal(order, want) {
			t.Errorf("read %v before the holder went on, want %v", order, want)
		}
		q.done()
		synctest.Wait()
		if want := []string{"small", "medium", "large"}; !slices.Equal(order, want) {
			t.Errorf("read %v, want %v", order, want)
		}
		if q.busy || len(q.waiting) > 0 {
			t.Errorf("not free at the end: %v, %d waiting", q.busy, len(q.waiting))
		}
	})
}
