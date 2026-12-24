package chain

import (
	"context"
	"sync"

	"github.com/wzshiming/bridge"
)

// Chains keeps the chains several dialers go by at once, or one after the other as a reload builds a dialer anew: what did
// not change of its hops stays connected, and keeps what it learnt of its servers. The zero value keeps none yet, and a
// nil Chains never does.
type Chains struct {
	mu   sync.Mutex
	kept map[string]*keptChain
}

type keptChain struct {
	key string
	// trunk is the chain it extends, in use as long as it is; nil for none.
	trunk  *keptChain
	dialer bridge.Dialer
	cancel context.CancelFunc
	users  int
}

// Get returns the chain of key until ctx ends: the one that is kept, or else the one build makes, in use until every ctx it
// was got for ended. trunk is the key of the chain it extends, which ctx was got for as well, if any: that lasts as long.
func (c *Chains) Get(ctx context.Context, trunk, key string, build func(ctx context.Context) (bridge.Dialer, error)) (bridge.Dialer, error) {
	if c == nil {
		return build(ctx)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	chain := c.kept[key]
	if chain == nil {
		using, cancel := context.WithCancel(context.WithoutCancel(ctx))
		dialer, err := build(using)
		if err != nil {
			cancel()
			return nil, err
		}
		chain = &keptChain{key: key, trunk: c.kept[trunk], dialer: dialer, cancel: cancel}
		if chain.trunk != nil {
			chain.trunk.users++
		}
		if c.kept == nil {
			c.kept = map[string]*keptChain{}
		}
		c.kept[key] = chain
	}
	chain.users++
	context.AfterFunc(ctx, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.release(chain)
	})
	return chain.dialer, nil
}

// release has chain be used once less. c.mu is held.
func (c *Chains) release(chain *keptChain) {
	if chain.users--; chain.users != 0 {
		return
	}
	delete(c.kept, chain.key)
	chain.cancel()
	if chain.trunk != nil {
		c.release(chain.trunk)
	}
}
