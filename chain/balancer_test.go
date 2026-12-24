package chain

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wzshiming/bridge"
	"github.com/wzshiming/permuteproxy"
)

const testWait = 5 * time.Second

// pipeDial dials pipes, whose far ends close with the test.
func pipeDial(t *testing.T) bridge.DialFunc {
	return func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		t.Cleanup(func() { server.Close() })
		return client, nil
	}
}

// oneHop is a chain of one node whose hops build builds.
func oneHop(t *testing.T, ctx context.Context, epoch *Epoch, address string, build func(ctx context.Context, address string) (bridge.Dialer, error)) bridge.Dialer {
	t.Helper()
	b := BridgeChain{Epoch: epoch, HopFunc: func(ctx context.Context, _ int, _ bridge.Dialer, address string) (bridge.Dialer, error) {
		return build(ctx, address)
	}}
	dialer, err := b.BridgeChain(ctx, nil, address)
	if err != nil {
		t.Fatal(err)
	}
	return dialer
}

func mustDial(t *testing.T, dialer bridge.Dialer) net.Conn {
	t.Helper()
	conn, err := dialer.DialContext(context.Background(), "tcp", target)
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

func TestBalancerFailsOverToTheLeastUsedURI(t *testing.T) {
	var calls []string
	dialer := oneHop(t, t.Context(), nil, "down|up", func(_ context.Context, address string) (bridge.Dialer, error) {
		return bridge.DialFunc(func(ctx context.Context, network, target string) (net.Conn, error) {
			calls = append(calls, address)
			if address == "down" {
				return nil, errTarget
			}
			return pipeDial(t)(ctx, network, target)
		}), nil
	})
	for range 3 {
		mustDial(t, dialer).Close()
	}
	// The failed URI counts as nine uses, so the dials after the failover stay on the other.
	if want := []string{"down", "up", "up", "up"}; !slices.Equal(calls, want) {
		t.Fatalf("hop dials = %q, want %q", calls, want)
	}
}

// TestBalancerStopsWithTheDial has no other URI tried for a dial that ended.
func TestBalancerStopsWithTheDial(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var calls atomic.Int32
	dialer := oneHop(t, t.Context(), nil, "a|b|c|d", func(context.Context, string) (bridge.Dialer, error) {
		return bridge.DialFunc(func(ctx context.Context, _, _ string) (net.Conn, error) {
			calls.Add(1)
			cancel()
			<-ctx.Done()
			return nil, ctx.Err()
		}), nil
	})
	if _, err := dialer.DialContext(ctx, "tcp", target); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want %v", err, context.Canceled)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("%d hops tried, want 1", got)
	}
}

func TestBalancerBuildsAHopOnceForConcurrentDials(t *testing.T) {
	var built atomic.Int32
	dialer := oneHop(t, t.Context(), nil, "a", func(context.Context, string) (bridge.Dialer, error) {
		built.Add(1)
		time.Sleep(10 * time.Millisecond)
		return pipeDial(t), nil
	})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			conn, err := dialer.DialContext(t.Context(), "tcp", target)
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
		})
	}
	wg.Wait()
	if got := built.Load(); got != 1 {
		t.Errorf("built %d hops, want 1", got)
	}
}

// TestBalancerReplacesItsHops builds a hop again once the epoch changed or the chain ended, and ends the one before as
// soon as what it carries is closed, not earlier.
func TestBalancerReplacesItsHops(t *testing.T) {
	var built []context.Context
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var epoch Epoch
	dialer := oneHop(t, ctx, &epoch, "a", func(ctx context.Context, _ string) (bridge.Dialer, error) {
		built = append(built, ctx)
		return pipeDial(t), nil
	})
	dial := func(hops int) net.Conn {
		t.Helper()
		conn := mustDial(t, dialer)
		if len(built) != hops {
			t.Fatalf("%d hops built, want %d", len(built), hops)
		}
		return conn
	}

	first, second := dial(1), dial(1)
	epoch.Next()
	third := dial(2)
	first.Close()
	first.Close()
	if built[0].Err() != nil {
		t.Fatal("the replaced hop ended under a conn it still carries")
	}
	second.Close()
	if built[0].Err() == nil {
		t.Fatal("the replaced hop did not end with nothing to carry")
	}

	cancel()
	// The end of the chain is told on a goroutine of its own.
	time.Sleep(50 * time.Millisecond)
	if built[1].Err() != nil {
		t.Fatal("the hop ended under a conn when the chain ended")
	}
	third.Close()
	if built[1].Err() == nil {
		t.Fatal("the hop did not end after the chain did")
	}
	// A client that stayed connected still gets through.
	dial(3).Close()
	if built[2].Err() == nil {
		t.Fatal("the hop built after the chain ended did not end")
	}
}

// TestBalancerHoldsTheHopOfAListener keeps the hop as long as its listener or a conn that accepted is open.
func TestBalancerHoldsTheHopOfAListener(t *testing.T) {
	var built context.Context
	ctx, cancel := context.WithCancel(context.Background())
	dialer := oneHop(t, ctx, nil, "a", func(ctx context.Context, _ string) (bridge.Dialer, error) {
		built = ctx
		return Local, nil
	})
	listener, err := dialer.(bridge.ListenConfig).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	client, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	listener.Close()
	time.Sleep(50 * time.Millisecond)
	if built.Err() != nil {
		t.Fatal("the hop ended under a conn its listener accepted")
	}
	conn.Close()
	if built.Err() == nil {
		t.Fatal("the hop did not end with its last conn")
	}
}

// stuckHops is a chain whose first hop keeps its dials waiting whatever their ctx says, as one does whose shared
// connection never comes up, and whose hops after it dial pipes. The hops built are sent to the channel it returns.
func stuckHops(t *testing.T, epoch *Epoch) (bridge.Dialer, <-chan struct{}) {
	built := make(chan struct{}, 10)
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	first := true
	return oneHop(t, t.Context(), epoch, "a", func(context.Context, string) (bridge.Dialer, error) {
		waits := first
		first = false
		built <- struct{}{}
		if !waits {
			return pipeDial(t), nil
		}
		return bridge.DialFunc(func(context.Context, string, string) (net.Conn, error) {
			<-stuck
			return nil, errTarget
		}), nil
	}), built
}

// TestBalancerLeavesAStaleHop has a dial that waits for a hop go on through a new one as the epoch ends, and one whose
// ctx ends return, whatever the hop does.
func TestBalancerLeavesAStaleHop(t *testing.T) {
	var epoch Epoch
	dialer, built := stuckHops(t, &epoch)
	dialed := make(chan error, 1)
	go func() {
		conn, err := dialer.DialContext(t.Context(), "tcp", target)
		if err == nil {
			conn.Close()
		}
		dialed <- err
	}()
	<-built
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := dialer.DialContext(ctx, "tcp", target); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the dial through the stuck hop = %v, want the end of its ctx", err)
	}
	epoch.Next()
	select {
	case err := <-dialed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(testWait):
		t.Fatal("the dial still waits for the stale hop")
	}
}

// TestBalancerReplacesAStalledHop has a new hop take the place of one that completes no dial.
func TestBalancerReplacesAStalledHop(t *testing.T) {
	dialer, built := stuckHops(t, nil)
	dialer.(*balancer).stall = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	var stalled sync.WaitGroup
	// The dial logs its end, which is not to reach the log of another test.
	defer stalled.Wait()
	defer cancel()
	stalled.Go(func() { dialer.DialContext(ctx, "tcp", target) })
	<-built
	deadline := time.Now().Add(testWait)
	for {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Millisecond)
		conn, err := dialer.DialContext(ctx, "tcp", target)
		cancel()
		if err == nil {
			conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the stalled hop still takes the dials: %v", err)
		}
	}
}

// watchedConn tells when it is closed.
type watchedConn struct {
	net.Conn
	once   sync.Once
	closed chan struct{}
}

func (c *watchedConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

// TestChainClosesItsSSHConnection has the connection an ssh hop keeps closed with the chain, once nothing goes through it.
func TestChainClosesItsSSHConnection(t *testing.T) {
	uri := startProxy(t, "ssh://u:p@127.0.0.1:0", Local)
	connections := make(chan *watchedConn, 4)
	base := bridge.DialFunc(func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		watched := &watchedConn{Conn: conn, closed: make(chan struct{})}
		connections <- watched
		return watched, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := BridgeChain{}
	dialer, err := b.BridgeChain(ctx, base, uri)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	conn, err := dialer.DialContext(context.Background(), "tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	connection := <-connections
	cancel()
	select {
	case <-connection.closed:
		t.Fatal("the ssh connection closed under a conn it still carries")
	case <-time.After(50 * time.Millisecond):
	}
	conn.Close()
	select {
	case <-connection.closed:
	case <-time.After(testWait):
		t.Fatal("the ssh connection stayed open after the chain ended")
	}
}

// TestChainLeavesAStuckSSHConnection has the dials that wait for the one connection of an ssh hop go on through a new one
// as the epoch ends: what takes over the network as the connection is made may leave it without an answer for good.
func TestChainLeavesAStuckSSHConnection(t *testing.T) {
	uri := startProxy(t, "ssh://u:p@127.0.0.1:0", permuteproxy.NetworkFuncs{DialContextFunc: pipeDial(t)})
	taken := make(chan struct{})
	var once sync.Once
	base := bridge.DialFunc(func(ctx context.Context, network, address string) (net.Conn, error) {
		var conn net.Conn
		once.Do(func() {
			var silent net.Conn
			conn, silent = net.Pipe()
			t.Cleanup(func() { silent.Close() })
			go io.Copy(io.Discard, silent)
			close(taken)
		})
		if conn != nil {
			return conn, nil
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	})
	var epoch Epoch
	b := BridgeChain{Epoch: &epoch}
	dialer, err := b.BridgeChain(t.Context(), base, uri)
	if err != nil {
		t.Fatal(err)
	}
	const dials = 5
	results := make(chan error, dials)
	for range dials {
		go func() {
			conn, err := dialer.DialContext(t.Context(), "tcp", target)
			if err == nil {
				conn.Close()
			}
			results <- err
		}()
	}
	<-taken
	epoch.Next()
	timeout := time.After(testWait)
	for range dials {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
		case <-timeout:
			t.Fatal("the dials still wait for the connection that was taken")
		}
	}
}

// TestHeldConnsKeepWhatTheyAre has a conn that can address any destination stay a net.PacketConn, and no other become one.
// tryingConn is a full cone conn that tells that a write would wait.
type tryingConn struct{ *net.UDPConn }

var errWouldWait = errors.New("would wait")

func (tryingConn) TryWriteToAddrPort([]byte, netip.AddrPort) (int, error) { return 0, errWouldWait }

func TestHeldConnsKeepWhatTheyAre(t *testing.T) {
	packets, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer packets.Close()
	if _, ok := holdConn(packets, func() {}).(net.PacketConn); ok {
		t.Error("a *net.UDPConn, which a dial connects to its peer, is held as a net.PacketConn")
	}
	if _, ok := holdConn(struct{ net.Conn }{}, func() {}).(net.PacketConn); ok {
		t.Error("a stream is held as a net.PacketConn")
	}
	full, ok := holdConn(struct{ *net.UDPConn }{packets}, func() {}).(interface {
		net.PacketConn
		WriteToAddrPort([]byte, netip.AddrPort) (int, error)
		ReadFromAddrPort([]byte) (int, netip.AddrPort, error)
	})
	if !ok {
		t.Fatal("a full cone conn is not held as a net.PacketConn")
	}
	self := packets.LocalAddr().(*net.UDPAddr).AddrPort()
	if _, err := full.WriteToAddrPort([]byte("x"), self); err != nil {
		t.Fatal(err)
	}
	if n, from, err := full.ReadFromAddrPort(make([]byte, 8)); err != nil || n != 1 || from != self {
		t.Fatalf("read %d from %v, %v; want 1 from %v", n, from, err, self)
	}
	for conn, want := range map[net.Conn]error{struct{ *net.UDPConn }{packets}: errors.ErrUnsupported, tryingConn{packets}: errWouldWait} {
		if _, err := holdConn(conn, func() {}).(interface {
			TryWriteToAddrPort([]byte, netip.AddrPort) (int, error)
		}).TryWriteToAddrPort([]byte("x"), self); !errors.Is(err, want) {
			t.Errorf("try to write with a %T = %v, want %v", conn, err, want)
		}
	}
}
