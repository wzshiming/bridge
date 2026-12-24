package chain

import (
	"context"
	"strings"

	"github.com/wzshiming/bridge"
	"github.com/wzshiming/bridge/config"
)

// BridgeChain crosses multiple hops, each one a permuteproxy URI.
type BridgeChain struct {
	DialerFunc func(dialer bridge.Dialer) bridge.Dialer

	// HopFunc, if not nil, builds the dialer of each hop in place of Hop: index is the place in the addresses of
	// the node the hop is one of, previous is the dialer of the hops crossed before it, and address is its URI.
	// It can wrap what Hop builds, as to count the traffic of each hop, or hand Hop another previous dialer.
	// A hop is built once, the first time it is used, and again once it was replaced, see Epoch. Building one keeps
	// the dials through its node waiting, so what it connects to is better left to its first dial.
	HopFunc HopFunc

	// Epoch, if not nil, has the hops built anew once it changed, see Epoch.
	Epoch *Epoch
}

// HopFunc builds the dialer of one hop of a BridgeChain, see BridgeChain.HopFunc. ctx ends once the hop is out of use and
// nothing it opened is open anymore: what the hop keeps, as the connection of an ssh hop, is to be closed then, as Hop does.
type HopFunc func(ctx context.Context, index int, previous bridge.Dialer, address string) (bridge.Dialer, error)

// NewBridgeChain create a new BridgeChain.
func NewBridgeChain() *BridgeChain {
	return &BridgeChain{
		DialerFunc: NewEnvDialer,
	}
}

// BridgeChain crosses the hops of addresses, the last one first, each a permuteproxy URI or several joined with "|".
//
// The chain is in use until ctx ends: each hop is closed then, as soon as nothing it opened is open anymore. What still
// dials through the chain afterwards gets through all the same.
func (b *BridgeChain) BridgeChain(ctx context.Context, dialer bridge.Dialer, addresses ...string) (bridge.Dialer, error) {
	for i := len(addresses) - 1; i >= 0; i-- {
		dialer = newBalancer(ctx, dialer, b.hop(i), strings.Split(addresses[i], "|"), b.Epoch)
	}
	return dialer, nil
}

// BridgeChainWithConfig crosses the hops of addresses as BridgeChain does, then wraps the chain with DialerFunc.
func (b *BridgeChain) BridgeChainWithConfig(ctx context.Context, dialer bridge.Dialer, addresses ...config.Node) (bridge.Dialer, error) {
	if len(addresses) == 0 {
		return dialer, nil
	}
	for i := len(addresses) - 1; i >= 0; i-- {
		dialer = newBalancer(ctx, dialer, b.hop(i), addresses[i].LB, b.Epoch)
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
