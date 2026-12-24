package chain

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/wzshiming/bridge"
	"github.com/wzshiming/bridge/internal/scheme"
	"github.com/wzshiming/bridge/logger"
)

// hopStall is how long a hop may leave a dial waiting while it completes no other before a new hop takes its place:
// one whose shared connection never comes up or never answers would keep every connection to come waiting as well.
const hopStall = 20 * time.Second

// balancer is one node of a chain, choosing among its URIs: each try takes the least used one, whose hop is built on
// first use, and a failed try counts against its URI, for up to half of the URIs and one more.
type balancer struct {
	addresses []string
	// logAddrs are the addresses as they are logged, without what they keep secret.
	logAddrs []string
	previous bridge.Dialer
	build    bridge.BridgeFunc
	epoch    *Epoch
	// stall is hopStall.
	stall time.Duration
	// ctx has the values the hops are built with; it never ends.
	ctx context.Context

	mu   sync.Mutex
	hops []*hop
	used []uint64
	// ended tells that the chain is no longer in use: the hops close once they carry nothing. What still dials through
	// it, such as a client that stayed connected, has them built again meanwhile.
	ended bool
}

// hop is a built hop of a balancer and what it still carries. Its fields after stale are guarded by the mutex of
// the balancer.
type hop struct {
	bridge.Dialer
	// close ends the ctx the hop was built with.
	close context.CancelFunc
	epoch uint64
	// stale closes once the epoch of the hop ended.
	stale <-chan struct{}
	// answered is when the hop last completed a dial, or failed one.
	answered time.Time
	// held counts the dials under way and what they opened, until each is closed. A retired hop is closed once it
	// holds nothing: what it carries may well go on.
	held    int
	retired bool
}

// newBalancer is the node of addresses over previous, in use until ctx ends, whose hops build builds, each with a ctx
// that ends once the hop is out of use and carries nothing. A nil epoch never changes.
func newBalancer(ctx context.Context, previous bridge.Dialer, build bridge.BridgeFunc, addresses []string, epoch *Epoch) *balancer {
	logAddrs := make([]string, len(addresses))
	for i, address := range addresses {
		logAddrs[i] = logAddr(address)
	}
	b := &balancer{
		addresses: addresses,
		logAddrs:  logAddrs,
		previous:  previous,
		build:     build,
		epoch:     epoch,
		stall:     hopStall,
		ctx:       context.WithoutCancel(ctx),
		hops:      make([]*hop, len(addresses)),
		used:      make([]uint64, len(addresses)),
	}
	context.AfterFunc(ctx, b.end)
	return b
}

func logAddr(address string) string {
	sch, addr, ok := scheme.SplitSchemeAddr(address)
	if !ok {
		return ""
	}
	p, ok := scheme.JoinSchemeAddr(sch, addr)
	if !ok || strings.Contains(p, "@") {
		return ""
	}
	return p
}

func (b *balancer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return try(ctx, b, "dial", network, address, func(ctx context.Context, h *hop, release func()) (net.Conn, error) {
		conn, err := h.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return holdConn(conn, release), nil
	})
}

func (b *balancer) Listen(ctx context.Context, network, address string) (net.Listener, error) {
	return try(ctx, b, "listen", network, address, func(ctx context.Context, h *hop, release func()) (net.Listener, error) {
		listen, ok := h.Dialer.(bridge.ListenConfig)
		if !ok {
			return nil, fmt.Errorf("the previous proxy %T %w listen", h.Dialer, errHopCannot)
		}
		listener, err := listen.Listen(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return &heldListener{Listener: listener, hold: func() func() { return b.hold(h) }, release: sync.OnceFunc(release)}, nil
	})
}

// ListenPacket binds a datagram socket at the far side of the hop, which is where the next hop's own sockets belong:
// a UDP relay's datagrams then cross this hop as its streams do, or fail if the hop carries none.
func (b *balancer) ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error) {
	return try(ctx, b, "listen packet", network, address, func(ctx context.Context, h *hop, release func()) (net.PacketConn, error) {
		listen, ok := h.Dialer.(bridge.ListenPacketConfig)
		if !ok {
			return nil, fmt.Errorf("the previous proxy %T %w listen packet", h.Dialer, errHopCannot)
		}
		conn, err := listen.ListenPacket(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return holdPacketConn(conn, release), nil
	})
}

// errHopCannot is what a hop that lacks an operation fails it with, before any target is tried.
var errHopCannot = errors.New("could not")

// errReplaced is the error of a dial through a hop another one took the place of.
var errReplaced = errors.New("the connection to the proxy was replaced")

// try has open open something for target through the hop of each try, which holds the hop until it calls release. A try
// whose hop is replaced as it waits is made again with the new one. The tries are logged as those of action.
func try[T io.Closer](ctx context.Context, b *balancer, action, network, target string, open func(ctx context.Context, h *hop, release func()) (T, error)) (T, error) {
	var (
		zero T
		errs []error
	)
	for len(errs) < len(b.addresses)/2+1 {
		index, h, err := b.pick()
		log := logger.Std.With("previous", b.logAddrs[index], "network", network)
		if err != nil {
			log.Warn("failed dial", "err", err)
		} else {
			var opened T
			opened, err = use(ctx, b, index, h, open)
			switch {
			case err == nil:
				log.Info("success "+action+" target", "target", target)
				return opened, nil
			case errors.Is(err, errReplaced):
				continue
			case errors.Is(err, errHopCannot):
				log.Warn("failed "+action, "err", err)
			default:
				log.Warn("failed "+action+" target", "err", err, "target", target)
			}
			if ctx.Err() != nil {
				return zero, errors.Join(append(errs, err)...)
			}
			b.mu.Lock()
			b.used[index] += 8
			b.mu.Unlock()
		}
		errs = append(errs, err)
	}
	return zero, errors.Join(errs...)
}

// use opens something with open through h, the hop at index that pick held. It gives up once ctx ends, though h may
// not heed it, as one that waits for the connection another dial makes, and once h is replaced: with errReplaced then.
func use[T io.Closer](ctx context.Context, b *balancer, index int, h *hop, open func(ctx context.Context, h *hop, release func()) (T, error)) (T, error) {
	type result struct {
		opened T
		err    error
	}
	// What is opened may live only as long as the ctx it was opened with.
	opening, cancel := context.WithCancel(ctx)
	release := sync.OnceFunc(func() {
		cancel()
		b.release(h)
	})
	results := make(chan result)
	left := make(chan struct{})
	began := time.Now()
	go func() {
		opened, err := open(opening, h, release)
		select {
		case results <- result{opened, err}:
		case <-left:
			if err == nil {
				opened.Close()
			}
		}
	}()
	leave := func(err error) (T, error) {
		close(left)
		release()
		var zero T
		return zero, err
	}
	stalled := time.NewTimer(b.stall)
	defer stalled.Stop()
	for {
		select {
		case r := <-results:
			b.mu.Lock()
			h.answered = time.Now()
			b.mu.Unlock()
			if r.err != nil {
				release()
			}
			return r.opened, r.err
		case <-ctx.Done():
			return leave(context.Cause(ctx))
		case <-h.stale:
			b.replace(index, h)
			return leave(errReplaced)
		case <-stalled.C:
			b.mu.Lock()
			idle := time.Since(h.answered)
			if h.answered.Before(began) {
				idle = time.Since(began)
			}
			b.mu.Unlock()
			if idle < b.stall {
				stalled.Reset(b.stall - idle)
				continue
			}
			// This dial goes on, as its target may be what keeps it waiting; those to come take another hop.
			b.replace(index, h)
		}
	}
}

// pick takes the least used URI and its hop, held until release; a hop that fails to build counts as 16 more uses.
func (b *balancer) pick() (int, *hop, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	index := 0
	for i, used := range b.used {
		if used < b.used[index] {
			index = i
		}
	}
	b.used[index]++
	epoch, stale := b.epoch.current()
	if h := b.hops[index]; h != nil && h.epoch != epoch {
		b.retire(index)
	}
	if b.hops[index] == nil {
		ctx, cancel := context.WithCancel(b.ctx)
		dialer, err := b.build(ctx, b.previous, b.addresses[index])
		if err != nil {
			cancel()
			b.used[index] += 16
			return index, nil, err
		}
		h := &hop{Dialer: dialer, close: cancel, epoch: epoch, stale: stale}
		b.hops[index] = h
	}
	h := b.hops[index]
	h.held++
	return index, h, nil
}

// hold holds h until the release it returns is called, once.
func (b *balancer) hold(h *hop) (release func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	h.held++
	return func() { b.release(h) }
}

func (b *balancer) release(h *hop) {
	b.mu.Lock()
	defer b.mu.Unlock()
	h.held--
	if h.held != 0 {
		return
	}
	if h.retired {
		h.close()
		return
	}
	if b.ended {
		for index := range b.hops {
			if b.hops[index] == h {
				b.retire(index)
			}
		}
	}
}

// end retires the hops that carry nothing, and has the others follow once they do not.
func (b *balancer) end() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ended = true
	for index, h := range b.hops {
		if h != nil && h.held == 0 {
			b.retire(index)
		}
	}
}

// replace takes h, the hop at index unless another one took its place, out of use.
func (b *balancer) replace(index int, h *hop) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.hops[index] == h {
		b.retire(index)
	}
}

// retire takes the hop at index out of use, and closes it unless it is held. b.mu is held.
func (b *balancer) retire(index int) {
	h := b.hops[index]
	b.hops[index] = nil
	h.retired = true
	if h.held == 0 {
		h.close()
	}
}
