package chain

import (
	"errors"
	"net"
	"net/netip"
	"sync"

	"github.com/wzshiming/bridge/internal/addrport"
)

// holdConn is inner, a net.PacketConn too when inner can address any destination, which calls release once closed.
func holdConn(inner net.Conn, release func()) net.Conn {
	held := &heldConn{Conn: inner, release: sync.OnceFunc(release)}
	if _, connected := inner.(*net.UDPConn); connected {
		return held
	}
	if packet, ok := inner.(net.PacketConn); ok {
		return &heldFullConeConn{heldConn: held, packets: packets{packet}}
	}
	return held
}

type heldConn struct {
	net.Conn
	release func()
}

func (c *heldConn) Close() error {
	defer c.release()
	return c.Conn.Close()
}

func (c *heldConn) CloseWrite() error {
	if closer, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return closer.CloseWrite()
	}
	return errors.ErrUnsupported
}

// RelayConn returns the conn it holds the hop for, see the interface RelayConn.
func (c *heldConn) RelayConn() net.Conn { return c.Conn }

type heldFullConeConn struct {
	*heldConn
	packets
}

// packets are the datagrams of a net.PacketConn, read and written with a netip.AddrPort too, see package addrport.
type packets struct{ inner net.PacketConn }

func (p packets) ReadFrom(b []byte) (int, net.Addr, error) { return p.inner.ReadFrom(b) }

func (p packets) WriteTo(b []byte, addr net.Addr) (int, error) { return p.inner.WriteTo(b, addr) }

func (p packets) ReadFromAddrPort(b []byte) (int, netip.AddrPort, error) {
	return addrport.ReadFrom(p.inner, b)
}

func (p packets) WriteToAddrPort(b []byte, addr netip.AddrPort) (int, error) {
	return addrport.WriteTo(p.inner, b, addr)
}

// TryWriteToAddrPort writes as WriteToAddrPort does, but fails in place of waiting, with the error of the conn it holds,
// or with errors.ErrUnsupported where that conn cannot tell.
func (p packets) TryWriteToAddrPort(b []byte, addr netip.AddrPort) (int, error) {
	return addrport.TryWriteTo(p.inner, b, addr)
}

type heldPacketConn struct {
	net.PacketConn
	packets
	release func()
}

// holdPacketConn is inner, which calls release once closed.
func holdPacketConn(inner net.PacketConn, release func()) net.PacketConn {
	return &heldPacketConn{PacketConn: inner, packets: packets{inner}, release: sync.OnceFunc(release)}
}

func (c *heldPacketConn) ReadFrom(b []byte) (int, net.Addr, error) { return c.packets.ReadFrom(b) }

func (c *heldPacketConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	return c.packets.WriteTo(b, addr)
}

func (c *heldPacketConn) Close() error {
	defer c.release()
	return c.PacketConn.Close()
}

// heldListener holds the hop for the listener and, with hold, for each conn it accepts, which may outlive it.
type heldListener struct {
	net.Listener
	hold    func() (release func())
	release func()
}

func (l *heldListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return holdConn(conn, l.hold()), nil
}

func (l *heldListener) Close() error {
	defer l.release()
	return l.Listener.Close()
}
