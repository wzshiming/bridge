package addrport

import (
	"net"
	"net/netip"
	"testing"
)

// overriding embeds a *net.UDPConn to change its ReadFrom and WriteTo, which must not be read past.
type overriding struct {
	*net.UDPConn
	read, written bool
}

func (c *overriding) ReadFrom(b []byte) (int, net.Addr, error) {
	c.read = true
	return c.UDPConn.ReadFrom(b)
}

func (c *overriding) WriteTo(b []byte, addr net.Addr) (int, error) {
	c.written = true
	return c.UDPConn.WriteTo(b, addr)
}

func TestReadFromAndWriteTo(t *testing.T) {
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	self := udp.LocalAddr().(*net.UDPAddr).AddrPort()
	over := &overriding{UDPConn: udp}
	for _, conn := range []net.PacketConn{udp, over} {
		if _, err := WriteTo(conn, []byte("x"), self); err != nil {
			t.Fatal(err)
		}
		if n, from, err := ReadFrom(conn, make([]byte, 8)); err != nil || n != 1 || from != self {
			t.Fatalf("ReadFrom of %T = %d, %v, %v; want 1, %v", conn, n, from, err, self)
		}
	}
	if !over.read || !over.written {
		t.Errorf("the methods of the conn were passed by: read %v, written %v", over.read, over.written)
	}
}

type textAddr string

func (textAddr) Network() string  { return "udp" }
func (a textAddr) String() string { return string(a) }

type from struct {
	net.PacketConn
	addr net.Addr
}

func (f from) ReadFrom([]byte) (int, net.Addr, error) { return 0, f.addr, nil }

func TestReadFromOtherAddresses(t *testing.T) {
	for addr, want := range map[net.Addr]netip.AddrPort{
		nil:                            {},
		textAddr("[::ffff:1.2.3.4]:5"): netip.MustParseAddrPort("1.2.3.4:5"),
		textAddr("example.com:5"):      {},
	} {
		if _, got, err := ReadFrom(from{addr: addr}, nil); err != nil || got != want {
			t.Errorf("address %v read as %v, %v; want %v", addr, got, err, want)
		}
	}
}
