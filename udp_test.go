package bridge_test

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

// TestPortForwardToUDP forwards a TCP port to a UDP target through a socks5 proxy: what a connection writes leaves as datagrams.
func TestPortForwardToUDP(t *testing.T) {
	echo, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		buf := make([]byte, 1024)
		for {
			n, from, err := echo.ReadFrom(buf)
			if err != nil {
				return
			}
			echo.WriteTo(buf[:n], from)
		}
	}()

	proxy := getRandomAddress()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		err := bridge(ctx, []string{proxy}, []string{"udp://" + echo.LocalAddr().String(), ProxyServer[0]})
		if err != nil {
			t.Log(err)
		}
	}()

	want := "ping"
	for i := 0; i != 10; i++ {
		err = func() error {
			conn, err := net.Dial("tcp", proxy)
			if err != nil {
				return err
			}
			defer conn.Close()
			if _, err := conn.Write([]byte(want)); err != nil {
				return err
			}
			conn.SetReadDeadline(time.Now().Add(time.Second))
			buf := make([]byte, len(want))
			if _, err := io.ReadFull(conn, buf); err != nil {
				return err
			}
			if string(buf) != want {
				t.Fatalf("echo = %q, want %q", buf, want)
			}
			return nil
		}()
		if err == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		t.Fatal(err)
	}
}
