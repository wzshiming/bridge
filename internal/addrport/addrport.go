// Package addrport reads and writes the address of a datagram as a netip.AddrPort, without the net.Addr that ReadFrom
// and WriteTo of a net.PacketConn pay for, where the conn can.
package addrport

import (
	"errors"
	"net"
	"net/netip"
)

// Reader is a conn that reads the address of a datagram as an AddrPort.
//
// The method is not ReadFromUDPAddrPort, which a conn that embeds a *net.UDPConn to change its ReadFrom has as well.
type Reader interface {
	ReadFromAddrPort(b []byte) (int, netip.AddrPort, error)
}

// Writer is a conn that writes a datagram to an AddrPort, see Reader.
type Writer interface {
	WriteToAddrPort(b []byte, addr netip.AddrPort) (int, error)
}

// TryWriter is a Writer that can tell a write that would wait, in place of waiting, see TryWriteTo.
type TryWriter interface {
	TryWriteToAddrPort(b []byte, addr netip.AddrPort) (int, error)
}

// ReadFrom reads a datagram from conn. The address is the zero AddrPort if it is no IP address and port.
func ReadFrom(conn net.PacketConn, b []byte) (int, netip.AddrPort, error) {
	switch conn := conn.(type) {
	case Reader:
		return conn.ReadFromAddrPort(b)
	case *net.UDPConn:
		return conn.ReadFromUDPAddrPort(b)
	}
	n, addr, err := conn.ReadFrom(b)
	switch addr := addr.(type) {
	case nil:
		return n, netip.AddrPort{}, err
	case *net.UDPAddr:
		return n, addr.AddrPort(), err
	}
	// An address that does not parse is left the zero AddrPort.
	from, _ := netip.ParseAddrPort(addr.String())
	return n, netip.AddrPortFrom(from.Addr().Unmap(), from.Port()), err
}

// WriteTo writes the datagram b to addr with conn.
func WriteTo(conn net.PacketConn, b []byte, addr netip.AddrPort) (int, error) {
	switch conn := conn.(type) {
	case Writer:
		return conn.WriteToAddrPort(b, addr)
	case *net.UDPConn:
		return conn.WriteToUDPAddrPort(b, addr)
	}
	return conn.WriteTo(b, net.UDPAddrFromAddrPort(addr))
}

// TryWriteTo writes the datagram b to addr with conn, if it is a TryWriter, and else fails with errors.ErrUnsupported.
func TryWriteTo(conn net.PacketConn, b []byte, addr netip.AddrPort) (int, error) {
	if conn, ok := conn.(TryWriter); ok {
		return conn.TryWriteToAddrPort(b, addr)
	}
	return 0, errors.ErrUnsupported
}
