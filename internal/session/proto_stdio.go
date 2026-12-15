package session

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"sync/atomic"
)

// stdioRPC is the plumbing the native protocol clients (Claude Code's
// stream-json, Codex's app-server JSON-RPC) share: newline-delimited JSON over
// a harness process's stdio, with outgoing requests waiting for their response
// by id. Each client embeds one per process and keeps its own message format.
//
// K is the request id type and R the response message type.
type stdioRPC[K comparable, R any] struct {
	rw     io.ReadWriteCloser
	wmu    sync.Mutex // serializes writes, one line at a time
	nextID atomic.Int64

	pmu     sync.Mutex
	pending map[K]chan R // outgoing requests waiting for their response
}

// writeLine writes v as one JSON line.
func (s *stdioRPC[K, R]) writeLine(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err = s.rw.Write(b)
	return err
}

// readLines calls handle with each line read until the stream ends, marking the
// harness alive on every line (conn may be nil in tests).
func (s *stdioRPC[K, R]) readLines(conn *harnessConn, handle func(line []byte)) {
	br := bufio.NewReaderSize(s.rw, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if conn != nil {
				conn.alive()
			}
			handle(line)
		}
		if err != nil {
			return
		}
	}
}

// call registers a request under id, sends it and waits for its response, the
// end of ctx, or done (the process ended). Once done is closed, failAll must
// answer whatever is still pending. closed is the error when done was already
// closed before sending, exited when it closes while waiting.
func (s *stdioRPC[K, R]) call(ctx context.Context, id K, done <-chan struct{}, send func() error, closed, exited string) (R, error) {
	var zero R
	ch := make(chan R, 1)
	s.pmu.Lock()
	select {
	case <-done:
		s.pmu.Unlock()
		return zero, errors.New(closed)
	default:
	}
	if s.pending == nil {
		s.pending = map[K]chan R{}
	}
	s.pending[id] = ch
	s.pmu.Unlock()

	if err := send(); err != nil {
		s.forget(id)
		return zero, err
	}
	select {
	case res := <-ch:
		return res, nil
	case <-ctx.Done():
		s.forget(id)
		return zero, ctx.Err()
	case <-done:
		return zero, errors.New(exited)
	}
}

func (s *stdioRPC[K, R]) forget(id K) {
	s.pmu.Lock()
	delete(s.pending, id)
	s.pmu.Unlock()
}

// resolve hands res to the request waiting under id, if any.
func (s *stdioRPC[K, R]) resolve(id K, res R) {
	s.pmu.Lock()
	ch := s.pending[id]
	delete(s.pending, id)
	s.pmu.Unlock()
	if ch != nil {
		ch <- res
	}
}

// failAll answers every pending request with res.
func (s *stdioRPC[K, R]) failAll(res R) {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	for id, ch := range s.pending {
		ch <- res
		delete(s.pending, id)
	}
}

// emitUpdate sends a raw ACP session update for sessionID to the connection's
// sessions (conn may be nil in tests).
func emitUpdate(conn *harnessConn, sessionID string, update map[string]any) {
	if conn == nil {
		return
	}
	raw, err := json.Marshal(update)
	if err != nil {
		return
	}
	conn.emitRawUpdate(sessionID, raw)
}
