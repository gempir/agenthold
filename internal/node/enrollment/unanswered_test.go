package enrollment

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"testing"
)

type denyAll struct{ acceptAll }

func (denyAll) Authenticate(context.Context, string) (Peer, error) { return Peer{}, ErrDenied }

// Only an attempt that no controller answered counts as unanswered: a
// controller that turns a node down must not be asked again as quickly.
func TestIsUnanswered(t *testing.T) {
	t.Parallel()
	controller, err := NewIdentity("controller")
	if err != nil {
		t.Fatal(err)
	}
	node, err := NewIdentity("node")
	if err != nil {
		t.Fatal(err)
	}
	pemData, err := node.MarshalPEM()
	if err != nil {
		t.Fatal(err)
	}
	listen := func(serve func(net.Listener)) string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go serve(ln)
		return ln.Addr().String()
	}
	each := func(handle func(net.Conn)) func(net.Listener) {
		return func(ln net.Listener) {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				handle(conn)
				_ = conn.Close()
			}
		}
	}
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = closed.Close()
	readHello := func(c net.Conn) { _, _ = c.Read(make([]byte, 1)) }
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{controller.Certificate}, ClientAuth: tls.RequireAnyClientCert}

	for name, c := range map[string]struct {
		addr        string
		fingerprint string
		want        bool
		is          error
	}{
		"nobody listens":                      {addr: closed.Addr().String(), want: true},
		"port forwarder without a controller": {addr: listen(each(readHello)), want: true},
		"not a controller": {addr: listen(each(func(c net.Conn) {
			readHello(c)
			_, _ = c.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n"))
		}))},
		"older controller": {addr: listen(each(func(c net.Conn) {
			conn := tls.Server(c, tlsConfig)
			readHello(conn)
			_ = conn.Close()
		})), is: errNoReply},
		"other certificate": {addr: listen(each(func(c net.Conn) {
			_ = tls.Server(c, tlsConfig).Handshake()
		})), fingerprint: node.Fingerprint, is: errPinMismatch},
		"revoked node": {addr: listen(func(ln net.Listener) {
			_ = (&Server{Identity: controller, Registry: denyAll{}}).Serve(t.Context(), ln)
		}), is: ErrDenied},
	} {
		t.Run(name, func(t *testing.T) {
			if c.fingerprint == "" {
				c.fingerprint = controller.Fingerprint
			}
			_, err := Connect(t.Context(), &State{Endpoint: c.addr, ControllerFingerprint: c.fingerprint, Identity: string(pemData)})
			if err == nil || IsUnanswered(err) != c.want || c.is != nil && !errors.Is(err, c.is) {
				t.Errorf("unanswered %v, want %v: %v", IsUnanswered(err), c.want, err)
			}
			if denied := errors.Is(c.is, ErrDenied) || errors.Is(c.is, errPinMismatch); IsDenied(err) != denied {
				t.Errorf("denied %v, want %v: %v", IsDenied(err), denied, err)
			}
		})
	}
	if IsUnanswered(nil) || IsUnanswered(context.DeadlineExceeded) {
		t.Error("an attempt that timed out later counts as unanswered")
	}
}

// A proxy that passes TLS through may route by the server name.
func TestConnectSendsServerName(t *testing.T) {
	t.Parallel()
	id, err := NewIdentity("node")
	if err != nil {
		t.Fatal(err)
	}
	pemData, err := id.MarshalPEM()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	name := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = tls.Server(conn, &tls.Config{MinVersion: tls.VersionTLS13, GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			name <- h.ServerName
			return nil, errors.New("seen")
		}}).Handshake()
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	if _, err := Connect(t.Context(), &State{Endpoint: "localhost:" + port, Identity: string(pemData)}); err == nil || IsUnanswered(err) {
		t.Fatalf("a TLS alert is an answer: %v", err)
	}
	if got := <-name; got != "localhost" {
		t.Errorf("server name %q", got)
	}
}
