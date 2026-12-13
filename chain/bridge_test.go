package chain

import (
	"errors"
	"net"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/wzshiming/hostmatcher"
	"github.com/wzshiming/permuteproxy"

	"github.com/wzshiming/bridge"
)

func TestProxyServersMergesOneAddress(t *testing.T) {
	for _, tt := range []struct {
		name    string
		listens []string
		want    []string
	}{
		{"alone", []string{"socks5://u:p@127.0.0.1:1"}, []string{"socks5://u:p@127.0.0.1:1"}},
		{"apart", []string{"socks5://127.0.0.1:1", "http://127.0.0.1:2"}, []string{"socks5://127.0.0.1:1", "http://127.0.0.1:2"}},
		{"what an earlier bridge wrote for a bare address", []string{"http://:1", "socks5://:1", "socks4://:1", "ssh://:1"}, []string{"any://:1"}},
		{"two of them", []string{"socks5://127.0.0.1:1", "http://127.0.0.1:1"}, []string{"any://127.0.0.1:1"}},
		{"with any", []string{"any://127.0.0.1:1", "socks5h://127.0.0.1:1"}, []string{"any://127.0.0.1:1"}},
		{"with credentials", []string{"http://u:p@127.0.0.1:1", "socks5://u:p@127.0.0.1:1"}, []string{"any://u:p@127.0.0.1:1"}},
		{"beside another", []string{"http://:1", "ss://aes-256-gcm:p@:2", "socks5://:1"}, []string{"any://:1", "ss://aes-256-gcm:p@:2"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			chains, labels, err := proxyServers(tt.listens)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(labels, tt.want) {
				t.Fatalf("labels = %q, want %q", labels, tt.want)
			}
			for i, c := range chains {
				want, err := permuteproxy.ParseURI(tt.want[i])
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(c, want) {
					t.Errorf("chain %d = %+v, want that of %q", i, c, tt.want[i])
				}
			}
		})
	}
}

func TestProxyServersRefusesWhatAnyCannotServe(t *testing.T) {
	for name, listens := range map[string][]string{
		"different credentials": {"http://u:p@127.0.0.1:1", "socks5://u:q@127.0.0.1:1"},
		"credentials on one":    {"http://u:p@127.0.0.1:1", "socks5://127.0.0.1:1"},
		"a protocol any lacks":  {"http://127.0.0.1:1", "ss://aes-256-gcm:p@127.0.0.1:1"},
		"a layered server":      {"http://127.0.0.1:1", "socks5+snappy://127.0.0.1:1"},
		"an option any lacks":   {"http://127.0.0.1:1", "ssh://127.0.0.1:1?allow_exec=true"},
	} {
		if _, labels, err := proxyServers(listens); err == nil {
			t.Errorf("%s: accepted as %q", name, labels)
		}
	}
}

// TestProxyListenPacketAllows checks the datagram socket of a proxy server reads the datagrams of allowed addresses alone.
func TestProxyListenPacketAllows(t *testing.T) {
	send := func(t *testing.T, to net.Addr, payload string) {
		t.Helper()
		conn, err := net.Dial("udp", to.String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.Write([]byte(payload)); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		name  string
		allow []string
		want  bool
	}{
		{"no list", nil, true},
		{"listed", []string{"127.0.0.1"}, true},
		{"not listed", []string{"192.0.2.1"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var allow hostmatcher.Matcher
			if tt.allow != nil {
				allow = hostmatcher.NewMatcher(tt.allow)
			}
			pc, err := proxyListenPacket(t.Context(), Local, "udp", "127.0.0.1:0", allow)
			if err != nil {
				t.Fatal(err)
			}
			defer pc.Close()
			send(t, pc.LocalAddr(), "ping")
			pc.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			buf := make([]byte, 16)
			n, _, err := pc.ReadFrom(buf)
			if got := err == nil && string(buf[:n]) == "ping"; got != tt.want {
				t.Fatalf("read %q, %v; want the datagram read: %v", buf[:n], err, tt.want)
			}
		})
	}
	if _, err := proxyListenPacket(t.Context(), struct{ bridge.ListenConfig }{Local}, "udp", "127.0.0.1:0", nil); !errors.Is(err, permuteproxy.ErrUnsupported) {
		t.Fatalf("over a base that binds no datagram socket = %v, want %v", err, permuteproxy.ErrUnsupported)
	}
}

// TestStreamServer checks what each server becomes when it listens through a proxy.
func TestStreamServer(t *testing.T) {
	for _, tt := range []struct {
		uri       string
		datagrams bool // it would take datagrams too on this machine
		refused   bool
	}{
		{"socks5://127.0.0.1:1", false, false},
		{"any://127.0.0.1:1", false, false},
		{"http+tls://127.0.0.1:1?tls_self_signed=true", false, false},
		{"ss://aes-256-gcm:p@127.0.0.1:1", true, false},
		{"socks5+quic://127.0.0.1:1?tls_self_signed=true", false, true},
		{"http+snappy+quic://127.0.0.1:1?tls_self_signed=true", false, true},
	} {
		c, err := permuteproxy.ParseURI(tt.uri)
		if err != nil {
			t.Fatal(err)
		}
		server, datagrams, err := streamServer(c)
		if tt.refused {
			if !errors.Is(err, permuteproxy.ErrUnsupported) {
				t.Errorf("%s: %v, want %v", tt.uri, err, permuteproxy.ErrUnsupported)
			}
			continue
		}
		if err != nil || datagrams != tt.datagrams || server.Endpoint.Network != "tcp" {
			t.Errorf("%s: over %q, datagrams %v, %v; want over tcp, datagrams %v", tt.uri, server.Endpoint.Network, datagrams, err, tt.datagrams)
		}
		if err := server.Validate(); err != nil {
			t.Errorf("%s: over tcp: %v", tt.uri, err)
		}
	}
}

func TestShowChainListenOrder(t *testing.T) {
	got := ShowChain([]string{"example.org:80"}, []string{":8080", "ssh://a", "ssh://b", "ssh://c"})
	want := `DIAL "tcp://example.org:80" <- LOCAL <- "ssh://c" <- "ssh://b" <- "ssh://a" <- "tcp://:8080" LISTEN` + "\n"
	if got != want {
		t.Errorf("ShowChain = %q, want %q", got, want)
	}
}
