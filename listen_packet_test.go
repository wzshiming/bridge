package bridge_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"

	bridgepkg "github.com/wzshiming/bridge"
)

type ctxKey struct{}

func TestListenPacketConfigFuncPassesArgumentsAndResults(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxKey{}, "marker")
	wantConn := &net.UDPConn{}
	wantErr := errors.New("listen packet failed")

	var gotCtx context.Context
	var gotNetwork, gotAddress string
	var lpc bridgepkg.ListenPacketConfig = bridgepkg.ListenPacketConfigFunc(func(ctx context.Context, network, address string) (net.PacketConn, error) {
		gotCtx, gotNetwork, gotAddress = ctx, network, address
		return wantConn, wantErr
	})

	conn, err := lpc.ListenPacket(ctx, "udp4", "127.0.0.1:9")
	if gotCtx != ctx {
		t.Errorf("wrapped func got ctx %v, want %v", gotCtx, ctx)
	}
	if gotNetwork != "udp4" || gotAddress != "127.0.0.1:9" {
		t.Errorf("wrapped func got (%q, %q), want (%q, %q)", gotNetwork, gotAddress, "udp4", "127.0.0.1:9")
	}
	if conn != wantConn {
		t.Errorf("ListenPacket returned conn %v, want %v", conn, wantConn)
	}
	if err != wantErr {
		t.Errorf("ListenPacket returned err %v, want %v", err, wantErr)
	}
}

func TestPacketDialerDialsWithItsDialerAndListensWithItsListenPacketConfig(t *testing.T) {
	errDial, errListen := errors.New("dial"), errors.New("listen packet")
	var calls []string
	var dialer bridgepkg.Dialer = bridgepkg.PacketDialer{
		Dialer: bridgepkg.DialFunc(func(ctx context.Context, network, address string) (net.Conn, error) {
			calls = append(calls, "dial "+network+" "+address)
			return nil, errDial
		}),
		ListenPacketConfig: bridgepkg.ListenPacketConfigFunc(func(ctx context.Context, network, address string) (net.PacketConn, error) {
			calls = append(calls, "listen "+network+" "+address)
			return nil, errListen
		}),
	}
	listen, ok := dialer.(bridgepkg.ListenPacketConfig)
	if !ok {
		t.Fatal("PacketDialer is not a ListenPacketConfig")
	}
	if _, err := dialer.DialContext(context.Background(), "tcp", "example.com:80"); err != errDial {
		t.Errorf("DialContext returned %v, want %v", err, errDial)
	}
	if _, err := listen.ListenPacket(context.Background(), "udp", ":0"); err != errListen {
		t.Errorf("ListenPacket returned %v, want %v", err, errListen)
	}
	want := []string{"dial tcp example.com:80", "listen udp :0"}
	if fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Errorf("calls = %q, want %q", calls, want)
	}
}
