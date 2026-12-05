package chain

import (
	"reflect"
	"slices"
	"testing"

	"github.com/wzshiming/permuteproxy"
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
				if !reflect.DeepEqual(c.Layers, want.Layers) || c.Endpoint.Address != want.Endpoint.Address || c.Endpoint.Network != "tcp" {
					t.Errorf("chain %d = %+v, want that of %q over tcp", i, c, tt.want[i])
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
