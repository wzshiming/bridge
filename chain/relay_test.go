package chain

import (
	"context"
	"io"
	"net"
	"testing"

	"github.com/wzshiming/bridge"
	"github.com/wzshiming/bridge/internal/dump"
)

// TestChainConnsAreRelayConns has the conns of a chain, through any number of hops, lead to the socket below them.
func TestChainConnsAreRelayConns(t *testing.T) {
	var socket net.Conn
	base := bridge.DialFunc(func(ctx context.Context, network, address string) (conn net.Conn, err error) {
		socket, err = pipeDial(t)(ctx, network, address)
		return socket, err
	})
	b := BridgeChain{HopFunc: func(_ context.Context, _ int, previous bridge.Dialer, _ string) (bridge.Dialer, error) {
		return previous, nil
	}}
	dialer, err := b.BridgeChain(t.Context(), base, "near", "far")
	if err != nil {
		t.Fatal(err)
	}
	conn := mustDial(t, dialer)
	defer conn.Close()
	outer, ok := conn.(RelayConn)
	if !ok {
		t.Fatalf("%T is no RelayConn", conn)
	}
	inner, ok := outer.RelayConn().(RelayConn)
	if !ok {
		t.Fatalf("%T, of the hop below, is no RelayConn", outer.RelayConn())
	}
	if inner.RelayConn() != socket || relayed(conn) != io.ReadWriter(socket) {
		t.Error("the conn does not lead to the socket below")
	}

	// What looks at the bytes is not passed by.
	dumped := dump.NewDumpConn(conn, true, "a", "b")
	if relayed(dumped) != io.ReadWriter(dumped) {
		t.Error("a conn that dumps what goes through it is passed by")
	}
}
