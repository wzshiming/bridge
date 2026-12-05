package chain

import (
	"context"
	"errors"
	"net"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wzshiming/hostmatcher"
	"github.com/wzshiming/permuteproxy"

	"github.com/wzshiming/bridge"
	"github.com/wzshiming/bridge/config"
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

// trace is the local network, noting what is dialed, listened at and bound through it.
type trace struct {
	permuteproxy.Network
	mu     sync.Mutex
	events []string
}

func (r *trace) note(event string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

// seen is each kind of event noted, once, in order: "dial tcp, packet udp".
func (r *trace) seen() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := slices.Clone(r.events)
	slices.Sort(events)
	return strings.Join(slices.Compact(events), ", ")
}

// count is how often event was noted.
func (r *trace) count(event string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, e := range r.events {
		if e == event {
			n++
		}
	}
	return n
}

func (r *trace) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	r.note("dial " + network)
	return r.Network.DialContext(ctx, network, address)
}

func (r *trace) Listen(ctx context.Context, network, address string) (net.Listener, error) {
	r.note("listen " + network)
	return r.Network.Listen(ctx, network, address)
}

func (r *trace) ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error) {
	r.note("packet " + network)
	return r.Network.ListenPacket(ctx, network, address)
}

// tracedChain starts a proxy for each hop and crosses them all from this machine.
// It returns the chain, what each proxy did for its clients and what the chain did on this machine itself.
// The first hop is the one nearest the target, the last the one dialed first; nc: is a hop without a proxy.
func tracedChain(t *testing.T, hops ...string) (d bridge.Dialer, proxies []*trace, own *trace) {
	t.Helper()
	uris := make([]string, len(hops))
	for i, hop := range hops {
		proxies = append(proxies, &trace{Network: Local})
		if uris[i] = hop; hop != "nc:" {
			uris[i] = startProxy(t, hop, proxies[i])
		}
	}
	own = &trace{Network: Local}
	d, err := Default.BridgeChain(t.Context(), own, uris...)
	if err != nil {
		t.Fatal(err)
	}
	return d, proxies, own
}

const (
	socks5Hop = "socks5://127.0.0.1:0"
	ssHop     = "ss://aes-256-gcm:p@127.0.0.1:0"
	httpHop   = "http://127.0.0.1:0"
	socks4Hop = "socks4://127.0.0.1:0"

	// What a proxy does for its client, or the chain on this machine:
	relays  = "packet udp"           // sends the datagrams from a socket of its own
	both    = "dial tcp, packet udp" // dials the next hop and relays the datagrams of that hop's relay
	streams = "dial tcp"             // dials the next hop, whose stream carries the datagrams
	runs    = "dial cmd"             // runs netcat, which sends the datagrams
	runsOn  = "dial cmd, dial tcp"   // dials the next hop and runs netcat for that hop's relay
)

// TestUDPThroughChain sends datagrams through chains and checks they take the chain's path: each proxy does for the hop
// behind it what that hop needs, a relay's own socket is bound at the far side of the hop before it, and this machine
// only reaches the hop dialed first.
func TestUDPThroughChain(t *testing.T) {
	_, noNetcat := exec.LookPath("nc")
	for _, tt := range []struct {
		name    string
		hops    []string
		proxies []string // what each hop's proxy does, in the order of hops
		own     string   // what the chain does on this machine
	}{
		{"socks5 over socks5", []string{socks5Hop, "socks5://u:p@127.0.0.1:0"}, []string{relays, both}, both},
		{"socks5 over shadowsocks", []string{socks5Hop, ssHop}, []string{relays, both}, both},
		{"shadowsocks over socks5", []string{ssHop, socks5Hop}, []string{relays, relays}, both},
		{"shadowsocks over shadowsocks", []string{ssHop, ssHop}, []string{relays, relays}, relays},
		{"three relays", []string{socks5Hop, ssHop, socks5Hop}, []string{relays, both, both}, both},
		{"four relays", []string{ssHop, socks5Hop, socks5Hop, ssHop}, []string{relays, relays, both, both}, both},
		{"socks5 over ssh", []string{socks5Hop, sshExec}, []string{relays, runsOn}, streams},
		{"shadowsocks over ssh", []string{ssHop, sshExec}, []string{relays, runs}, streams},
		{"shadowsocks over ssh over socks5", []string{ssHop, sshExec, socks5Hop}, []string{relays, runs, streams}, streams},
		{"socks5 over ssh over http", []string{socks5Hop, sshExec, httpHop}, []string{relays, runsOn, streams}, streams},
		{"ssh over socks5", []string{sshExec, socks5Hop}, []string{runs, streams}, streams},
		{"ssh over ssh", []string{sshExec, sshExec}, []string{runs, streams}, streams},
		{"ssh over http over socks4", []string{sshExec, httpHop, socks4Hop}, []string{runs, streams, streams}, streams},
		{"ssh over shadowsocks over ssh", []string{sshExec, ssHop, sshExec}, []string{runs, streams, streams}, streams},
		{"nc run by ssh over http", []string{"nc:", sshExec, httpHop}, []string{"", runs, streams}, streams},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if noNetcat != nil && (slices.Contains(tt.hops, sshExec) || slices.Contains(tt.hops, "nc:")) {
				t.Skipf("nc unavailable: %v", noNetcat)
			}
			d, proxies, own := tracedChain(t, tt.hops...)
			echoUDP(t, d, startEcho(t), "ping")
			for i, proxy := range proxies {
				if got := proxy.seen(); got != tt.proxies[i] {
					t.Errorf("the proxy of hop %d, %s, did %q for its clients, want %q", i, tt.hops[i], got, tt.proxies[i])
				}
			}
			if got := own.seen(); got != tt.own {
				t.Errorf("this machine did %q, want %q", got, tt.own)
			}
			if got := own.count("packet udp"); got > 1 {
				t.Errorf("this machine bound %d datagram sockets, want one at most", got)
			}
		})
	}
}

// TestUDPDatagramsThroughChain checks a chain keeps datagrams apart and whole: several sizes, in turn, over connections
// to two targets at once.
func TestUDPDatagramsThroughChain(t *testing.T) {
	d, _, _ := tracedChain(t, socks5Hop, ssHop, socks5Hop)
	var wg sync.WaitGroup
	for range 2 {
		echo := startEcho(t)
		wg.Go(func() {
			conn, err := d.DialContext(t.Context(), "udp", echo)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			buf := make([]byte, 2048)
			for _, size := range []int{1, 2, 64, 512, 1000} {
				want := strings.Repeat(string(rune('a'+size%26)), size)
				err := errors.New("unsent")
				// A datagram may be lost; one of another size, late, is not this one's echo.
				for try := 0; try < 20 && err != nil; try++ {
					if _, err = conn.Write([]byte(want)); err != nil {
						break
					}
					conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
					for err == nil {
						var n int
						if n, err = conn.Read(buf); err == nil && string(buf[:n]) == want {
							break
						} else if err == nil && n >= size {
							t.Errorf("%s: echo of %d bytes = %d bytes %.16q", echo, size, n, buf[:n])
							return
						}
					}
				}
				if err != nil {
					t.Errorf("%s: no echo of %d bytes: %v", echo, size, err)
					return
				}
			}
		})
	}
	wg.Wait()
}

// TestUDPThroughBalancedHop checks a hop of several proxies carries the datagrams of the hop behind it through each.
func TestUDPThroughBalancedHop(t *testing.T) {
	a, b := &trace{Network: Local}, &trace{Network: Local}
	balanced := startProxy(t, socks5Hop, a) + "|" + startProxy(t, socks5Hop, b)
	echo := startEcho(t)
	for range 4 {
		// Each chain is new, so each picks among the proxies afresh; within one the least used is picked.
		d, err := Default.BridgeChain(t.Context(), Local, startProxy(t, ssHop, Local), balanced)
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			echoUDP(t, d, echo, "ping")
		}
	}
	for name, proxy := range map[string]*trace{"first": a, "second": b} {
		if got := proxy.seen(); got != relays {
			t.Errorf("the %s proxy did %q for its clients, want %q", name, got, relays)
		}
	}
}

// TestUDPThroughEnvDialer checks a chain built as the command builds it, with no_proxy set, still binds a relay's
// socket through the hop before it.
func TestUDPThroughEnvDialer(t *testing.T) {
	old := NoProxy
	NoProxy = hostmatcher.NewMatcher([]string{"elsewhere.test"})
	defer func() { NoProxy = old }()

	near := &trace{Network: Local}
	own := &trace{Network: Local}
	d, err := Default.BridgeChainWithConfig(t.Context(), own,
		config.Node{LB: []string{startProxy(t, ssHop, Local)}},
		config.Node{LB: []string{startProxy(t, socks5Hop, near)}},
	)
	if err != nil {
		t.Fatal(err)
	}
	// The chain is a hop for one more, as each -p after the first is: its socket is bound through the chain too.
	if _, ok := d.(bridge.ListenPacketConfig); !ok {
		t.Fatalf("%T cannot bind datagram sockets", d)
	}
	echoUDP(t, d, startEcho(t), "ping")
	if got := near.seen(); got != relays {
		t.Errorf("the proxy dialed first did %q for its clients, want %q", got, relays)
	}
	if got := own.seen(); got != both {
		t.Errorf("this machine did %q, want %q", got, both)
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

// TestUDPRefusedBehindStreamHops checks a UDP relay behind a hop that carries streams alone fails, rather than send its datagrams around that hop.
func TestUDPRefusedBehindStreamHops(t *testing.T) {
	echo := startEcho(t)
	for _, before := range []string{httpHop, socks4Hop} {
		for _, hops := range [][]string{{socks5Hop, before}, {ssHop, before}, {ssHop, socks5Hop, before}, {socks5Hop, before, socks5Hop}} {
			name := strings.Join(hops, " over ")
			d, _, own := tracedChain(t, hops...)
			conn, err := d.DialContext(t.Context(), "udp", echo)
			if err == nil {
				conn.Close()
			}
			if !errors.Is(err, permuteproxy.ErrUnsupported) {
				t.Errorf("%s: dial udp = %v, want %v", name, err, permuteproxy.ErrUnsupported)
			}
			if got := own.count("packet udp"); got != 0 {
				t.Errorf("%s: bound %d datagram sockets on this machine, want none", name, got)
			}
			// Streams still cross every hop.
			if conn, err := d.DialContext(t.Context(), "tcp", "192.0.2.1:1"); err == nil {
				conn.Close()
			} else if errors.Is(err, permuteproxy.ErrUnsupported) {
				t.Errorf("%s: dial tcp = %v", name, err)
			}
		}
	}
}

func TestLocalUDP(t *testing.T) {
	echoUDP(t, Local, startEcho(t), "ping")
}
