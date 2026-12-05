package bridge_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/wzshiming/permuteproxy"

	"github.com/wzshiming/bridge/chain"
)

// freeUDPAddress is a loopback address whose port is free for datagrams and streams alike.
func freeUDPAddress(t *testing.T) string {
	t.Helper()
	for range 100 {
		pc, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := pc.LocalAddr().String()
		l, err := net.Listen("tcp", address)
		pc.Close()
		if err == nil {
			l.Close()
			return address
		}
	}
	t.Fatal("no port free for udp and tcp")
	return ""
}

// TestProxyOverQUIC serves proxies in proxy mode over quic, which is carried by datagrams rather than a listener.
func TestProxyOverQUIC(t *testing.T) {
	want := "OK"
	target := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte(want))
	}))
	defer target.Close()

	for _, scheme := range []string{"socks5+quic", "http+quic", "http+snappy+quic"} {
		t.Run(scheme, func(t *testing.T) {
			address := freeUDPAddress(t)
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			go func() {
				if err := bridge(ctx, []string{scheme + "://" + address + "?tls_self_signed=true"}, []string{"-"}); err != nil {
					t.Log(err)
				}
			}()

			d, err := chain.Default.BridgeChain(ctx, chain.Local, scheme+"://"+address+"?tls_skip_verify=true")
			if err != nil {
				t.Fatal(err)
			}
			client := http.Client{
				Transport: &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true},
				Timeout:   5 * time.Second,
			}
			for i := 0; i != 10; i++ {
				err = func() error {
					resp, err := client.Get(target.URL)
					if err != nil {
						return err
					}
					defer resp.Body.Close()
					data, err := io.ReadAll(resp.Body)
					if err != nil {
						return err
					}
					if string(data) != want {
						t.Fatalf("got %q, want %q", data, want)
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
		})
	}
}

// TestProxyShadowsocksUDP checks a shadowsocks server in proxy mode takes datagrams at the port it listens at.
func TestProxyShadowsocksUDP(t *testing.T) {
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

	address := freeUDPAddress(t)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		if err := bridge(ctx, []string{"ss://aes-256-gcm:p@" + address}, []string{"-"}); err != nil {
			t.Log(err)
		}
	}()

	d, err := chain.Default.BridgeChain(ctx, chain.Local, "ss://aes-256-gcm:p@"+address)
	if err != nil {
		t.Fatal(err)
	}
	want := "ping"
	for i := 0; i != 20; i++ {
		err = func() error {
			conn, err := d.DialContext(ctx, "udp", echo.LocalAddr().String())
			if err != nil {
				return err
			}
			defer conn.Close()
			if _, err := conn.Write([]byte(want)); err != nil {
				return err
			}
			conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			buf := make([]byte, 64)
			n, err := conn.Read(buf)
			if err != nil {
				return err
			}
			if string(buf[:n]) != want {
				t.Fatalf("echo = %q, want %q", buf[:n], want)
			}
			return nil
		}()
		if err == nil {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
}

// TestProxyListenThroughChain checks what proxy mode serves when it listens through a proxy: a server's streams, not
// its datagrams, so a server over quic is refused and a shadowsocks server takes streams alone.
func TestProxyListenThroughChain(t *testing.T) {
	want := "OK"
	target := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte(want))
	}))
	defer target.Close()

	// ProxyServer[3] is an ssh proxy, which listens for its clients.
	through := ProxyServer[3]

	t.Run("quic", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		err := bridge(ctx, []string{"socks5+quic://" + freeUDPAddress(t) + "?tls_self_signed=true", through}, []string{"-"})
		if !errors.Is(err, permuteproxy.ErrUnsupported) {
			t.Fatalf("bridge = %v, want %v", err, permuteproxy.ErrUnsupported)
		}
	})

	for _, scheme := range []string{"ss://aes-256-gcm:p@", "socks5://", "http+snappy://"} {
		t.Run(scheme, func(t *testing.T) {
			uri := scheme + freeUDPAddress(t)
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			go func() {
				if err := bridge(ctx, []string{uri, through}, []string{"-"}); err != nil {
					t.Log(err)
				}
			}()

			d, err := chain.Default.BridgeChain(ctx, chain.Local, uri)
			if err != nil {
				t.Fatal(err)
			}
			client := http.Client{
				Transport: &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true},
				Timeout:   5 * time.Second,
			}
			for i := 0; i != 10; i++ {
				err = func() error {
					resp, err := client.Get(target.URL)
					if err != nil {
						return err
					}
					defer resp.Body.Close()
					data, err := io.ReadAll(resp.Body)
					if err != nil {
						return err
					}
					if string(data) != want {
						t.Fatalf("got %q, want %q", data, want)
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
		})
	}
}
