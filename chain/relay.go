package chain

import (
	"io"
	"net"
)

// RelayConn is a conn that passes its reads, writes, deadlines and copies on to the one it wraps as they are, as those a
// chain dials and accepts do. A copy may go to the conn RelayConn returns in its place, which is a socket often, for the
// system to move the bytes. Closing is not passed by: it is the RelayConn that is to be closed.
//
// A conn that looks at the bytes or the time they take, as to count or to log them, is to have no such method.
type RelayConn interface {
	net.Conn
	// RelayConn returns the wrapped conn, which may be a RelayConn itself.
	RelayConn() net.Conn
}

var (
	_ RelayConn = (*heldConn)(nil)
	_ RelayConn = (*heldFullConeConn)(nil)
)

// relayed is what c reads and writes through, below each RelayConn.
func relayed(c io.ReadWriter) io.ReadWriter {
	for {
		relay, ok := c.(RelayConn)
		if !ok {
			return c
		}
		c = relay.RelayConn()
	}
}
