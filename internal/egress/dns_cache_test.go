package egress

import (
	"context"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

func TestDNSCacheServesCachedAnswersAndRewritesID(t *testing.T) {
	t.Parallel()
	var upstreamHits atomic.Int32
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			upstreamHits.Add(1)
			var p dnsmessage.Parser
			hdr, err := p.Start(buf[:n])
			if err != nil {
				continue
			}
			q, err := p.Question()
			if err != nil {
				continue
			}
			b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
				ID: hdr.ID, Response: true, RecursionDesired: true, RecursionAvailable: true,
			})
			_ = b.StartQuestions()
			_ = b.Question(q)
			_ = b.StartAnswers()
			_ = b.AResource(
				dnsmessage.ResourceHeader{Name: q.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
				dnsmessage.AResource{A: [4]byte{93, 184, 216, 34}},
			)
			out, _ := b.Finish()
			_, _ = pc.WriteTo(out, addr)
		}
	}()

	names := NewNameCache()
	d := &DNS{
		Agents:   staticAgents{a: &Agent{ID: "ag_1"}},
		Names:    names,
		Upstream: pc.LocalAddr().String(),
	}
	makeQuery := func(id uint16) []byte {
		b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: id, RecursionDesired: true})
		_ = b.StartQuestions()
		_ = b.Question(dnsmessage.Question{
			Name:  dnsmessage.MustNewName("example.com."),
			Type:  dnsmessage.TypeA,
			Class: dnsmessage.ClassINET,
		})
		out, err := b.Finish()
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	res1 := d.Handle(context.Background(), makeQuery(0x1111), netip.MustParseAddr("10.213.0.2"), "udp")
	res2 := d.Handle(context.Background(), makeQuery(0x2222), netip.MustParseAddr("10.213.0.2"), "udp")
	if res1 == nil || res2 == nil {
		t.Fatal("expected DNS responses")
	}
	if upstreamHits.Load() != 1 {
		t.Fatalf("upstream hits = %d, want 1 (second query should hit cache)", upstreamHits.Load())
	}
	var p dnsmessage.Parser
	hdr, err := p.Start(res2)
	if err != nil || hdr.ID != 0x2222 {
		t.Fatalf("cached reply tx ID = %#x, err = %v, want 0x2222", hdr.ID, err)
	}
	if got := names.Lookup("ag_1", netip.MustParseAddr("93.184.216.34")); got != "example.com" {
		t.Fatalf("name cache = %q, want example.com", got)
	}
}
