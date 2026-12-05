package bridge_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/wzshiming/permuteproxy"
	_ "github.com/wzshiming/permuteproxy/protocols/all"

	"github.com/wzshiming/bridge/chain"
	"github.com/wzshiming/bridge/logger"
)

var ctx = context.Background()

func bridge(ctx context.Context, listens, dials []string) error {
	b := chain.NewBridge(logger.Std, false)
	return b.Bridge(ctx, listens, dials)
}

func MustProxy(addr string) (uri string) {
	uri, err := newProxy(addr)
	if err != nil {
		panic(err)
	}
	return uri
}

// newProxy serves the proxy addr names until the tests end, on a free port when it names port 0, and returns its URI.
func newProxy(addr string) (uri string, err error) {
	u, err := url.Parse(addr)
	if err != nil {
		return "", err
	}
	// The listener is bound here and handed to the server, so no other test takes its port in between.
	l, err := net.Listen("tcp", u.Host)
	if err != nil {
		return "", err
	}
	u.Host = l.Addr().String()
	serve := *u
	// An ssh proxy is served by any://, whose ssh is anyproxy's: permuteproxy's own ssh server
	// makes the remote-listen tests fail now and then.
	if serve.Scheme == "ssh" {
		serve.Scheme = "any"
	}
	c, err := permuteproxy.ParseURI(serve.String())
	if err != nil {
		l.Close()
		return "", err
	}
	srv, err := permuteproxy.ServerEngine{Base: permuteproxy.NetworkFuncs{
		ListenFunc: func(context.Context, string, string) (net.Listener, error) { return l, nil },
	}}.Server(c)
	if err != nil {
		l.Close()
		return "", err
	}
	go func() {
		if err := srv.Run(ctx); err != nil {
			slog.Error("run", "err", err)
		}
	}()
	return u.String(), nil
}

var ProxyServer = []string{
	"socks5://127.0.0.1:0",
	"socks4://127.0.0.1:0",
	"http://127.0.0.1:0",
	"ssh://127.0.0.1:0",
	"http://h:p@127.0.0.1:0",
	"socks4://s4@127.0.0.1:0",
	"socks5://s5:p@127.0.0.1:0",
	"ssh://s:p@127.0.0.1:0",
	"http+snappy://127.0.0.1:45670",
	"socks4+snappy://127.0.0.1:45671",
	"socks5+snappy://127.0.0.1:45672",
}

func init() {
	for i, proxy := range ProxyServer {
		ProxyServer[i] = MustProxy(proxy)
		logger.Std.Info(ProxyServer[i])
	}
}

func TestPortForward(t *testing.T) {
	want := "OK"
	ser := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte(want))
	}))

	u, err := url.Parse(ser.URL)
	if err != nil {
		t.Fatal(err)
	}

	proxy := getRandomAddress()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		err := bridge(ctx, []string{proxy}, append([]string{u.Host}, ProxyServer...))
		if err != nil {
			t.Log(err)
		}
	}()

	cli := http.Client{}

	for i := 0; i != 10; i++ {
		resp, e := cli.Get("http://" + proxy)
		if e != nil {
			err = e
			time.Sleep(time.Second)
			continue
		}
		data, e := io.ReadAll(resp.Body)
		if err != nil {
			err = e
			time.Sleep(time.Second)
			continue
		}
		resp.Body.Close()
		if string(data) != want {
			err = fmt.Errorf("want %q, got %q", want, data)
			time.Sleep(time.Second)
			continue
		}
		err = nil
		break
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestPortForwardWithRemoteListen(t *testing.T) {
	want := "OK"
	ser := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte(want))
	}))

	u, err := url.Parse(ser.URL)
	if err != nil {
		t.Fatal(err)
	}

	proxy := getRandomAddress()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		err := bridge(ctx, append([]string{proxy}, ProxyServer...), []string{u.Host})
		if err != nil {
			t.Log(err)
		}
	}()

	cli := http.Client{}

	for i := 0; i != 10; i++ {
		resp, e := cli.Get("http://" + proxy)
		if e != nil {
			err = e
			time.Sleep(time.Second)
			continue
		}
		data, e := io.ReadAll(resp.Body)
		if err != nil {
			err = e
			time.Sleep(time.Second)
			continue
		}
		resp.Body.Close()
		if string(data) != want {
			err = fmt.Errorf("want %q, got %q", want, data)
			time.Sleep(time.Second)
			continue
		}
		err = nil
		break
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestProxy(t *testing.T) {
	want := "OK"
	ser := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte(want))
	}))

	u, err := url.Parse(ser.URL)
	if err != nil {
		t.Fatal(err)
	}

	proxy := getRandomAddress()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		err := bridge(ctx, []string{proxy}, append([]string{"-"}, ProxyServer...))
		if err != nil {
			t.Log(err)
		}
	}()

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = func(request *http.Request) (*url.URL, error) {
		return url.Parse("http://" + proxy)
	}
	cli := http.Client{
		Transport: transport,
	}
	for i := 0; i != 10; i++ {
		resp, e := cli.Get("http://" + u.Host)
		if e != nil {
			err = e
			time.Sleep(time.Second)
			continue
		}
		data, e := io.ReadAll(resp.Body)
		if err != nil {
			err = e
			time.Sleep(time.Second)
			continue
		}
		resp.Body.Close()
		if string(data) != want {
			err = fmt.Errorf("want %q, got %q", want, data)
			time.Sleep(time.Second)
			continue
		}
		err = nil
		break
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestProxyWithRemoteListen(t *testing.T) {
	want := "OK"
	ser := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte(want))
	}))

	u, err := url.Parse(ser.URL)
	if err != nil {
		t.Fatal(err)
	}

	proxy := getRandomAddress()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		err := bridge(ctx, append([]string{proxy}, ProxyServer...), []string{"-"})
		if err != nil {
			t.Log(err)
		}
	}()

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = func(request *http.Request) (*url.URL, error) {
		return url.Parse("http://" + proxy)
	}
	cli := http.Client{
		Transport: transport,
	}
	for i := 0; i != 10; i++ {
		resp, e := cli.Get("http://" + u.Host)
		if e != nil {
			err = e
			time.Sleep(time.Second)
			continue
		}
		data, e := io.ReadAll(resp.Body)
		if err != nil {
			err = e
			time.Sleep(time.Second)
			continue
		}
		resp.Body.Close()
		if string(data) != want {
			err = fmt.Errorf("want %q, got %q", want, data)
			time.Sleep(time.Second)
			continue
		}
		err = nil
		break
	}
	if err != nil {
		t.Fatal(err)
	}
}

func getRandomAddress() string {
	addr, err := net.Listen("tcp", ":0")
	if err != nil {
		return ""
	}
	defer addr.Close()
	return addr.Addr().String()
}
