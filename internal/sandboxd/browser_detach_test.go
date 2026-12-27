package sandboxd

import "testing"

type detachedPage struct {
	BrowserPage
	done   chan struct{}
	closes int
}

func (p *detachedPage) Done() <-chan struct{} { return p.done }
func (p *detachedPage) Close() error          { p.closes++; return nil }

func TestDetachedPageIsClosed(t *testing.T) {
	t.Parallel()
	p := &detachedPage{done: make(chan struct{})}
	close(p.done)
	b := browserCtl{page: p}
	if b.alive() || p.closes != 1 || b.page != nil {
		t.Fatal("detached browser was not released")
	}
}
