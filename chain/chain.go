package chain

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"

	"github.com/wzshiming/bridge"
	"github.com/wzshiming/bridge/config"
	"github.com/wzshiming/bridge/internal/scheme"
	"github.com/wzshiming/bridge/logger"
)

// BridgeChain crosses multiple hops, each one a permuteproxy URI.
type BridgeChain struct {
	DialerFunc func(dialer bridge.Dialer) bridge.Dialer

	// HopFunc, if not nil, builds the dialer of each hop in place of Hop: index is the place in the addresses of
	// the node the hop is one of, previous is the dialer of the hops crossed before it, and address is its URI.
	// It can wrap what Hop builds, as to count the traffic of each hop, or hand Hop another previous dialer.
	// A hop is built once, the first time it is used.
	HopFunc HopFunc
}

// HopFunc builds the dialer of one hop of a BridgeChain, see BridgeChain.HopFunc.
type HopFunc func(ctx context.Context, index int, previous bridge.Dialer, address string) (bridge.Dialer, error)

// NewBridgeChain create a new BridgeChain.
func NewBridgeChain() *BridgeChain {
	return &BridgeChain{
		DialerFunc: NewEnvDialer,
	}
}

// BridgeChain crosses the hops of addresses, the last one first, each a permuteproxy URI or several joined with "|".
func (b *BridgeChain) BridgeChain(ctx context.Context, dialer bridge.Dialer, addresses ...string) (bridge.Dialer, error) {
	for i := len(addresses) - 1; i >= 0; i-- {
		dialer = newBackoffManager(dialer, b.hop(i), strings.Split(addresses[i], "|"))
	}
	return dialer, nil
}

// BridgeChainWithConfig crosses the hops of addresses as BridgeChain does, then wraps the chain with DialerFunc.
func (b *BridgeChain) BridgeChainWithConfig(ctx context.Context, dialer bridge.Dialer, addresses ...config.Node) (bridge.Dialer, error) {
	if len(addresses) == 0 {
		return dialer, nil
	}
	for i := len(addresses) - 1; i >= 0; i-- {
		dialer = newBackoffManager(dialer, b.hop(i), addresses[i].LB)
	}
	if b.DialerFunc != nil {
		dialer = b.DialerFunc(dialer)
	}
	return dialer, nil
}

// hop returns what builds the hops of the node at index: HopFunc if there is one, Hop otherwise.
func (b *BridgeChain) hop(index int) bridge.BridgeFunc {
	if b.HopFunc == nil {
		return Hop
	}
	return func(ctx context.Context, previous bridge.Dialer, address string) (bridge.Dialer, error) {
		return b.HopFunc(ctx, index, previous, address)
	}
}

type backoffManager struct {
	addresses []string
	logAddrs  []string
	dialers   []bridge.Dialer

	baseDialer bridge.Dialer

	bridgeFunc bridge.BridgeFunc

	backoffCount map[int]uint64

	mut sync.Mutex
}

func newBackoffManager(baseDialer bridge.Dialer, bridgeFunc bridge.BridgeFunc, addresses []string) *backoffManager {
	logAddrs := make([]string, len(addresses))
	for i, address := range addresses {
		logAddrs[i] = logAddr(address)
	}
	return &backoffManager{
		addresses:    addresses,
		logAddrs:     logAddrs,
		dialers:      make([]bridge.Dialer, len(addresses)),
		baseDialer:   baseDialer,
		bridgeFunc:   bridgeFunc,
		backoffCount: map[int]uint64{},
	}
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

func (u *backoffManager) useLeastIndex() int {
	min := uint64(math.MaxUint64)

	var index int
	for i := range u.addresses {
		if u.backoffCount[i] < min {
			min = u.backoffCount[i]
			index = i
		}
	}

	u.backoffCount[index]++

	if min > math.MaxInt32 {
		for i := range u.backoffCount {
			u.backoffCount[i] -= math.MaxInt32
		}
	}
	return index
}

func (u *backoffManager) backoff(index int, count uint64) {
	u.mut.Lock()
	defer u.mut.Unlock()
	u.backoffCount[index] += count
}

// errHopCannot is what a hop that lacks an operation fails it with, before any target is tried.
var errHopCannot = errors.New("could not")

// pick takes the least backed off hop, building its dialer the first time.
func (u *backoffManager) pick(ctx context.Context, network string) (int, bridge.Dialer, string, error) {
	u.mut.Lock()
	index := u.useLeastIndex()
	addr := u.addresses[index]
	previous := u.logAddrs[index]
	dialer := u.dialers[index]
	u.mut.Unlock()

	if dialer != nil {
		return index, dialer, previous, nil
	}
	d, err := u.bridgeFunc(ctx, u.baseDialer, addr)
	if err != nil {
		logger.Std.Warn("failed dial", "err", err, "previous", previous, "network", network)
		u.backoff(index, 16)
		return index, nil, previous, err
	}
	u.mut.Lock()
	u.dialers[index] = d
	u.mut.Unlock()
	return index, d, previous, nil
}

// try does op on a hop, retrying on others for up to half of them, and backs off a hop op fails on.
func try[T any](ctx context.Context, u *backoffManager, action, network, target string, op func(bridge.Dialer) (T, error)) (T, error) {
	var errs []error
	tryTimes := len(u.addresses)/2 + 1
	for i := 0; i < tryTimes; i++ {
		index, dialer, previous, err := u.pick(ctx, network)
		if err == nil {
			var t T
			t, err = op(dialer)
			if err == nil {
				logger.Std.Info("success "+action+" target", "previous", previous, "network", network, "target", target)
				return t, nil
			}
			if errors.Is(err, errHopCannot) {
				logger.Std.Warn("failed "+action, "err", err, "previous", previous, "network", network)
			} else {
				logger.Std.Warn("failed "+action+" target", "err", err, "previous", previous, "network", network, "target", target)
			}
			u.backoff(index, 8)
		}
		errs = append(errs, err)
	}
	var zero T
	return zero, errors.Join(errs...)
}

func (u *backoffManager) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return try(ctx, u, "dial", network, address, func(d bridge.Dialer) (net.Conn, error) {
		return d.DialContext(ctx, network, address)
	})
}

func (u *backoffManager) Listen(ctx context.Context, network, address string) (net.Listener, error) {
	return try(ctx, u, "listen", network, address, func(d bridge.Dialer) (net.Listener, error) {
		l, ok := d.(bridge.ListenConfig)
		if !ok {
			return nil, fmt.Errorf("the previous proxy %T %w listen", d, errHopCannot)
		}
		return l.Listen(ctx, network, address)
	})
}

// ListenPacket binds a datagram socket at the far side of the hop, which is where the next hop's own sockets belong:
// a UDP relay's datagrams then cross this hop as its streams do, or fail if the hop carries none.
func (u *backoffManager) ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error) {
	return try(ctx, u, "listen packet", network, address, func(d bridge.Dialer) (net.PacketConn, error) {
		l, ok := d.(bridge.ListenPacketConfig)
		if !ok {
			return nil, fmt.Errorf("the previous proxy %T %w listen packet", d, errHopCannot)
		}
		return l.ListenPacket(ctx, network, address)
	})
}
