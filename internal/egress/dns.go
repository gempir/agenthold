package egress

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	dnsCacheMaxEntries = 2048
	dnsCacheMaxTTL     = 5 * time.Minute
)

type dnsCacheKey struct {
	name  string
	qtype dnsmessage.Type
	class dnsmessage.Class
}

type dnsCacheEntry struct {
	wire    []byte
	expires time.Time
}

// DNS answers sandboxes' DNS queries: queries from known agents are
// forwarded upstream, and the answers are recorded so the proxy knows which
// name a later TCP connection to an address was for.
type DNS struct {
	Agents   Agents
	Names    *NameCache
	Upstream string // host:port

	cacheMu sync.RWMutex
	cache   map[dnsCacheKey]dnsCacheEntry
}

// UpstreamFromResolvConf returns the first nameserver of /etc/resolv.conf.
func UpstreamFromResolvConf() string {
	f, err := os.Open("/etc/resolv.conf")
	if err != nil {
		return "1.1.1.1:53"
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && fields[0] == "nameserver" {
			return net.JoinHostPort(fields[1], "53")
		}
	}
	return "1.1.1.1:53"
}

// ServeUDP answers queries on pc.
func (d *DNS) ServeUDP(pc net.PacketConn) error {
	buf := make([]byte, 4096)
	for {
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			return err
		}
		q := append([]byte(nil), buf[:n]...)
		go func() {
			src, ok := addrOf(addr)
			if !ok {
				return
			}
			if res := d.Handle(context.Background(), q, src, "udp"); res != nil {
				_, _ = pc.WriteTo(res, addr)
			}
		}()
	}
}

// ServeTCP answers queries over TCP.
func (d *DNS) ServeTCP(ln net.Listener) error {
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer c.Close()
			src, ok := addrOf(c.RemoteAddr())
			if !ok {
				return
			}
			for {
				_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
				var l [2]byte
				if _, err := io.ReadFull(c, l[:]); err != nil {
					return
				}
				q := make([]byte, binary.BigEndian.Uint16(l[:]))
				if _, err := io.ReadFull(c, q); err != nil {
					return
				}
				res := d.Handle(context.Background(), q, src, "tcp")
				if res == nil {
					return
				}
				binary.BigEndian.PutUint16(l[:], uint16(len(res)))
				if _, err := c.Write(append(l[:], res...)); err != nil {
					return
				}
			}
		}()
	}
}

func addrOf(a net.Addr) (netip.Addr, bool) {
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return netip.Addr{}, false
	}
	return ap.Addr().Unmap(), true
}

// Handle answers one query from src.
func (d *DNS) Handle(ctx context.Context, q []byte, src netip.Addr, network string) []byte {
	var p dnsmessage.Parser
	hdr, err := p.Start(q)
	if err != nil {
		return nil
	}
	question, err := p.Question()
	if err != nil {
		return reply(hdr, nil, dnsmessage.RCodeFormatError)
	}
	agent, err := d.Agents.AgentForSource(ctx, src)
	if err != nil || agent == nil {
		return reply(hdr, &question, dnsmessage.RCodeRefused)
	}
	cacheKey := dnsCacheKey{
		name:  strings.ToLower(question.Name.String()),
		qtype: question.Type,
		class: question.Class,
	}
	if cached := d.cacheGet(cacheKey, hdr.ID); cached != nil {
		d.record(agent.ID, cached)
		return cached
	}
	res, err := d.forward(ctx, q, network)
	if err != nil {
		return reply(hdr, &question, dnsmessage.RCodeServerFailure)
	}
	d.cachePut(cacheKey, res)
	d.record(agent.ID, res)
	return res
}

func (d *DNS) cacheGet(key dnsCacheKey, txID uint16) []byte {
	d.cacheMu.RLock()
	e, ok := d.cache[key]
	d.cacheMu.RUnlock()
	if !ok || time.Now().After(e.expires) || len(e.wire) < 2 {
		return nil
	}
	out := append([]byte(nil), e.wire...)
	binary.BigEndian.PutUint16(out[0:2], txID)
	return out
}

func (d *DNS) cachePut(key dnsCacheKey, wire []byte) {
	if len(wire) < 12 {
		return
	}
	var p dnsmessage.Parser
	hdr, err := p.Start(wire)
	if err != nil || hdr.RCode != dnsmessage.RCodeSuccess || hdr.Truncated {
		return
	}
	if err := p.SkipAllQuestions(); err != nil {
		return
	}
	var minTTL uint32
	hasAnswer := false
	for {
		h, err := p.AnswerHeader()
		if err != nil {
			break
		}
		if !hasAnswer || h.TTL < minTTL {
			minTTL = h.TTL
			hasAnswer = true
		}
		if err := p.SkipAnswer(); err != nil {
			return
		}
	}
	if !hasAnswer || minTTL == 0 {
		return
	}
	ttl := min(time.Duration(minTTL)*time.Second, dnsCacheMaxTTL)
	now := time.Now()
	d.cacheMu.Lock()
	if d.cache == nil {
		d.cache = make(map[dnsCacheKey]dnsCacheEntry, 128)
	}
	if len(d.cache) >= dnsCacheMaxEntries {
		for k, v := range d.cache {
			if now.After(v.expires) {
				delete(d.cache, k)
			}
		}
		if len(d.cache) >= dnsCacheMaxEntries {
			// Evict one arbitrary entry to stay bounded.
			for k := range d.cache {
				delete(d.cache, k)
				break
			}
		}
	}
	d.cache[key] = dnsCacheEntry{
		wire:    append([]byte(nil), wire...),
		expires: now.Add(ttl),
	}
	d.cacheMu.Unlock()
}

func (d *DNS) forward(ctx context.Context, q []byte, network string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var dialer net.Dialer
	c, err := dialer.DialContext(ctx, network, d.Upstream)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	_ = c.SetDeadline(deadline)
	if network == "tcp" {
		var l [2]byte
		binary.BigEndian.PutUint16(l[:], uint16(len(q)))
		if _, err := c.Write(append(l[:], q...)); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(c, l[:]); err != nil {
			return nil, err
		}
		res := make([]byte, binary.BigEndian.Uint16(l[:]))
		_, err = io.ReadFull(c, res)
		return res, err
	}
	if _, err := c.Write(q); err != nil {
		return nil, err
	}
	buf := make([]byte, 4096)
	n, err := c.Read(buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

func (d *DNS) record(agentID string, res []byte) {
	if d.Names == nil {
		return
	}
	var p dnsmessage.Parser
	if _, err := p.Start(res); err != nil {
		return
	}
	q, err := p.Question()
	if err != nil {
		return
	}
	if err := p.SkipAllQuestions(); err != nil {
		return
	}
	name := strings.ToLower(strings.TrimSuffix(q.Name.String(), "."))
	for {
		h, err := p.AnswerHeader()
		if err != nil {
			return
		}
		ttl := time.Duration(h.TTL) * time.Second
		switch h.Type {
		case dnsmessage.TypeA:
			r, err := p.AResource()
			if err != nil {
				return
			}
			d.Names.Add(agentID, name, netip.AddrFrom4(r.A), ttl)
		case dnsmessage.TypeAAAA:
			r, err := p.AAAAResource()
			if err != nil {
				return
			}
			d.Names.Add(agentID, name, netip.AddrFrom16(r.AAAA), ttl)
		default:
			if err := p.SkipAnswer(); err != nil {
				return
			}
		}
	}
}

func reply(q dnsmessage.Header, question *dnsmessage.Question, rcode dnsmessage.RCode) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: q.ID, Response: true, RecursionDesired: q.RecursionDesired, RecursionAvailable: true, RCode: rcode})
	if question != nil {
		_ = b.StartQuestions()
		_ = b.Question(*question)
	}
	out, err := b.Finish()
	if err != nil {
		return nil
	}
	return out
}
