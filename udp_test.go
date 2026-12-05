package bridge_test

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

// TestPortForwardToUDP forwards a TCP port to a UDP target through socks5 proxies: what a connection writes leaves as datagrams.
func TestPortForwardToUDP(t *testing.T) {
	for name, hops := range map[string][]string{
		"one proxy":     {ProxyServer[0]},
		"two proxies":   {ProxyServer[0], ProxyServer[6]},
		"three proxies": {ProxyServer[6], ProxyServer[0], ProxyServer[6]},
	} {
		t.Run(name, func(t *testing.T) {
			portForwardToUDP(t, hops)
		})
	}
}

func portForwardToUDP(t *testing.T, hops []string) {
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
		err := bridge(ctx, []string{proxy}, append([]string{"udp://" + echo.LocalAddr().String()}, hops...))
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
