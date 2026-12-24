package chain

import "sync"

// Epoch tells the times apart between which the sockets of this machine leave it another way, as when a VPN comes up:
// a hop may carry all its connections over one it keeps, as those of ssh and quic do, whose socket still goes the old
// way. A hop built at an epoch before the current one takes no new connection: another one is built in its place, for
// the dials that wait for the old one as well. The zero value is the first epoch.
type Epoch struct {
	mu    sync.Mutex
	count uint64
	ended chan struct{}
}

// Next ends the current epoch.
func (e *Epoch) Next() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.count++
	if e.ended != nil {
		close(e.ended)
		e.ended = nil
	}
}

// current is the current epoch and a channel that closes once it ended; a nil Epoch never ends.
func (e *Epoch) current() (uint64, <-chan struct{}) {
	if e == nil {
		return 0, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ended == nil {
		e.ended = make(chan struct{})
	}
	return e.count, e.ended
}
