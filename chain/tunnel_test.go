package chain

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/wzshiming/bridge/internal/dump"
	"github.com/wzshiming/bridge/internal/idle"
	"github.com/wzshiming/bridge/internal/pool"
)

// tcpPair is both ends of a TCP connection.
func tcpPair(t *testing.T) (client, server *net.TCPConn) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(); accepted.Close() })
	conn.SetDeadline(time.Now().Add(testWait))
	accepted.SetDeadline(time.Now().Add(testWait))
	return conn.(*net.TCPConn), accepted.(*net.TCPConn)
}

func waitTunnel(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("tunnel = %v", err)
		}
	case <-time.After(testWait):
		t.Fatal("the tunnel did not end")
	}
}

// TestTunnelAnswersAHalfClosedClient has the answer come through that a target sends once the client is done sending.
func TestTunnelAnswersAHalfClosedClient(t *testing.T) {
	for name, wrap := range map[string]func(net.Conn) net.Conn{
		"plain":  func(c net.Conn) net.Conn { return c },
		"held":   func(c net.Conn) net.Conn { return holdConn(c, func() {}) },
		"idle":   func(c net.Conn) net.Conn { return idle.NewIdleConn(c, time.Hour) },
		"dumped": func(c net.Conn) net.Conn { return dump.NewDumpConn(c, true, "a", "b") },
	} {
		t.Run(name, func(t *testing.T) {
			client, near := tcpPair(t)
			far, target := tcpPair(t)
			done := make(chan error, 1)
			go func() { done <- tunnel(wrap(far), wrap(near)) }()

			if _, err := client.Write([]byte("ask")); err != nil {
				t.Fatal(err)
			}
			client.CloseWrite()
			if got, err := io.ReadAll(target); err != nil || string(got) != "ask" {
				t.Fatalf("the target read %q, %v", got, err)
			}
			if _, err := target.Write([]byte("answer")); err != nil {
				t.Fatal(err)
			}
			target.Close()
			if got, err := io.ReadAll(client); err != nil || string(got) != "answer" {
				t.Fatalf("the client read %q, %v", got, err)
			}
			waitTunnel(t, done)
		})
	}
}

// TestTunnelClosesWhatCannotHalfClose ends with the first way whose end cannot be passed on.
func TestTunnelClosesWhatCannotHalfClose(t *testing.T) {
	client, near := net.Pipe()
	far, target := net.Pipe()
	defer target.Close()
	done := make(chan error, 1)
	go func() { done <- tunnel(far, near) }()
	client.Close()
	waitTunnel(t, done)
	target.SetDeadline(time.Now().Add(testWait))
	if _, err := target.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("the target read %v, want EOF", err)
	}
}

// lateConn reads something only once released, though it was closed, as stdin does.
type lateConn struct {
	release chan struct{}
	read    chan []byte
}

func (c *lateConn) Read(b []byte) (int, error) {
	<-c.release
	c.read <- b
	return 0, io.EOF
}
func (c *lateConn) Write(b []byte) (int, error) { return len(b), nil }
func (c *lateConn) Close() error                { return nil }

// TestTunnelKeepsTheBufferOfARead has no other connection get the buffer that a read outlasting the tunnel fills.
func TestTunnelKeepsTheBufferOfARead(t *testing.T) {
	late := &lateConn{release: make(chan struct{}), read: make(chan []byte, 1)}
	near, client := net.Pipe()
	client.Close()
	if err := tunnel(near, late); err != nil {
		t.Fatal(err)
	}
	taken := map[*byte]bool{}
	for range 64 {
		taken[&pool.Bytes.Get()[0]] = true
	}
	close(late.release)
	if buf := <-late.read; taken[&buf[0]] {
		t.Fatal("the buffer still read into was handed to another connection")
	}
}
