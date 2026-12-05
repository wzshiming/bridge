package chain

import (
	"context"
	"errors"
	"net"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wzshiming/permuteproxy"

	"github.com/wzshiming/bridge"
)

// startProxy serves the proxy uri names on a free loopback port until the test ends and returns its URI as a client dials it.
func startProxy(t *testing.T, uri string, upstream permuteproxy.Network) string {
	t.Helper()
	c, err := permuteproxy.ParseURI(uri)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c.Endpoint.Address = l.Addr().String()
	engine := permuteproxy.ServerEngine{
		// A server that takes datagrams binds them at the port its streams are accepted at.
		Base: permuteproxy.NetworkFuncs{
			ListenFunc: func(context.Context, string, string) (net.Listener, error) { return l, nil },
			ListenPacketFunc: func(ctx context.Context, network, _ string) (net.PacketConn, error) {
				return (&net.ListenConfig{}).ListenPacket(ctx, network, l.Addr().String())
			},
		},
		Upstream: upstream,
	}
	srv, err := engine.Server(c)
	if err != nil {
		l.Close()
		t.Fatal(err)
	}
	go srv.Run(context.Background())
	t.Cleanup(func() { srv.Close() })
	// The client's URI is the server's without what only a server takes.
	for i := range c.Layers {
		delete(c.Layers[i].Options, "allow_exec")
	}
	client, err := c.URI()
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// echoUDP sends a datagram to echo through d and checks it comes back.
func echoUDP(t *testing.T, d bridge.Dialer, echo, payload string) {
	t.Helper()
	conn, err := d.DialContext(t.Context(), "udp", echo)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	buf := make([]byte, 64)
	// A datagram may be lost, above all the first through a relay that is still starting.
	for range 20 {
		if _, err = conn.Write([]byte(payload)); err != nil {
			t.Fatal(err)
		}
		conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		var n int
		if n, err = conn.Read(buf); err == nil {
			if string(buf[:n]) != payload {
				t.Fatalf("echo = %q, want %q", buf[:n], payload)
			}
			return
		}
	}
	t.Fatalf("no echo: %v", err)
}

// sshExec is an ssh server that runs commands, which is how an ssh hop reaches udp: it runs netcat there.
const sshExec = "ssh://u:p@127.0.0.1:0?allow_exec=true"

// TestUDPThroughHop sends a datagram to a UDP target through each hop that carries them.
func TestUDPThroughHop(t *testing.T) {
	_, noNetcat := exec.LookPath("nc")
	for _, tt := range []struct {
		name   string
		hop    string
		netcat bool // the hop runs nc
	}{
		{"socks5", "socks5://127.0.0.1:0", false},
		{"socks5 with credentials", "socks5://u:p@127.0.0.1:0", false},
		{"shadowsocks", "ss://aes-256-gcm:p@127.0.0.1:0", false},
		{"ssh", sshExec, true},
		{"nc", "nc:", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.netcat && noNetcat != nil {
				t.Skipf("nc unavailable: %v", noNetcat)
			}
			hop := tt.hop
			if hop != "nc:" {
				hop = startProxy(t, hop, Local)
			}
			d, err := Default.BridgeChain(t.Context(), Local, hop)
			if err != nil {
				t.Fatal(err)
			}
			echoUDP(t, d, startEcho(t), "ping")
		})
	}
}

// TestUDPThroughChain sends a datagram through chains: the first address is the hop nearest the target, the last the one dialed first.
// A hop that relays datagrams from a socket of its own binds it at the far side of the hop before, so they cross every hop.
func TestUDPThroughChain(t *testing.T) {
	if _, err := exec.LookPath("nc"); err != nil {
		t.Skipf("nc unavailable: %v", err)
	}
	for _, tt := range []struct {
		name string
		hops []string
	}{
		{"socks5 over socks5", []string{"socks5://127.0.0.1:0", "socks5://u:p@127.0.0.1:0"}},
		{"shadowsocks over socks5", []string{"ss://aes-256-gcm:p@127.0.0.1:0", "socks5://127.0.0.1:0"}},
		{"socks5 over shadowsocks over socks5", []string{"socks5://127.0.0.1:0", "ss://aes-256-gcm:p@127.0.0.1:0", "socks5://127.0.0.1:0"}},
		{"socks5 over ssh", []string{"socks5://127.0.0.1:0", sshExec}},
		{"shadowsocks over ssh over socks5", []string{"ss://aes-256-gcm:p@127.0.0.1:0", sshExec, "socks5://127.0.0.1:0"}},
		{"ssh over socks5", []string{sshExec, "socks5://127.0.0.1:0"}},
		{"ssh over ssh", []string{sshExec, sshExec}},
		// No ssh hop is right behind an http one: the http client drops what a target sends with the proxy's answer, as an ssh server does its banner.
		{"ssh over socks4 over http", []string{sshExec, "socks4://127.0.0.1:0", "http://127.0.0.1:0"}},
		{"ssh over shadowsocks over ssh", []string{sshExec, "ss://aes-256-gcm:p@127.0.0.1:0", sshExec}},
		{"nc run by ssh over socks5 over http", []string{"nc:", sshExec, "socks5://127.0.0.1:0", "http://127.0.0.1:0"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			hops := make([]string, len(tt.hops))
			for i, hop := range tt.hops {
				if hops[i] = hop; hop != "nc:" {
					hops[i] = startProxy(t, hop, Local)
				}
			}
			d, err := Default.BridgeChain(t.Context(), Local, hops...)
			if err != nil {
				t.Fatal(err)
			}
			echoUDP(t, d, startEcho(t), "ping")
		})
	}
}

// TestUDPRefusedByStreamHops checks a hop that carries streams alone fails a UDP dial rather than send it another way.
func TestUDPRefusedByStreamHops(t *testing.T) {
	echo := startEcho(t)
	for _, hop := range []string{"http://127.0.0.1:0", "socks4://127.0.0.1:0"} {
		d, err := Default.BridgeChain(t.Context(), Local, startProxy(t, hop, Local))
		if err != nil {
			t.Fatal(err)
		}
		conn, err := d.DialContext(t.Context(), "udp", echo)
		if err == nil {
			conn.Close()
		}
		if !errors.Is(err, permuteproxy.ErrUnsupported) {
			t.Errorf("%s: dial udp = %v, want %v", hop, err, permuteproxy.ErrUnsupported)
		}
	}
}

// counting is the local network, counting the datagram sockets bound through it.
type counting struct {
	permuteproxy.Network
	sockets atomic.Int32
}

func (c *counting) ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error) {
	c.sockets.Add(1)
	return c.Network.ListenPacket(ctx, network, address)
}

// TestUDPCrossesEarlierHops checks the datagrams of a UDP relay leave from the hop before it, not from this machine.
func TestUDPCrossesEarlierHops(t *testing.T) {
	for _, relay := range []string{"socks5://127.0.0.1:0", "ss://aes-256-gcm:p@127.0.0.1:0"} {
		t.Run(relay, func(t *testing.T) {
			// near is the hop dialed first; what it binds for its clients is counted.
			near := &counting{Network: Local}
			hops := []string{startProxy(t, relay, Local), startProxy(t, "socks5://127.0.0.1:0", near)}
			// own counts the sockets the chain binds on this machine itself: the one that reaches near's relay.
			own := &counting{Network: Local}
			d, err := Default.BridgeChain(t.Context(), own, hops...)
			if err != nil {
				t.Fatal(err)
			}
			echoUDP(t, d, startEcho(t), "ping")
			if got := near.sockets.Load(); got == 0 {
				t.Error("the hop before the relay bound no datagram socket: the datagrams went around it")
			}
			if got := own.sockets.Load(); got != 1 {
				t.Errorf("the chain bound %d datagram sockets on this machine, want 1", got)
			}
		})
	}
}

// TestUDPRefusedBehindStreamHops checks a UDP relay behind a hop that carries streams alone fails, rather than send its datagrams around that hop.
func TestUDPRefusedBehindStreamHops(t *testing.T) {
	echo := startEcho(t)
	for _, before := range []string{"http://127.0.0.1:0", "socks4://127.0.0.1:0"} {
		for _, relay := range []string{"socks5://127.0.0.1:0", "ss://aes-256-gcm:p@127.0.0.1:0"} {
			own := &counting{Network: Local}
			d, err := Default.BridgeChain(t.Context(), own, startProxy(t, relay, Local), startProxy(t, before, Local))
			if err != nil {
				t.Fatal(err)
			}
			conn, err := d.DialContext(t.Context(), "udp", echo)
			if err == nil {
				conn.Close()
			}
			if !errors.Is(err, permuteproxy.ErrUnsupported) {
				t.Errorf("%s over %s: dial udp = %v, want %v", relay, before, err, permuteproxy.ErrUnsupported)
			}
			if got := own.sockets.Load(); got != 0 {
				t.Errorf("%s over %s: bound %d datagram sockets on this machine, want none", relay, before, got)
			}
			// Streams still cross both hops.
			if conn, err := d.DialContext(t.Context(), "tcp", "192.0.2.1:1"); err == nil {
				conn.Close()
			} else if errors.Is(err, permuteproxy.ErrUnsupported) {
				t.Errorf("%s over %s: dial tcp = %v", relay, before, err)
			}
		}
	}
}

func TestLocalUDP(t *testing.T) {
	echoUDP(t, Local, startEcho(t), "ping")
}
