package chain

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/rand"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wzshiming/bridge"
	"github.com/wzshiming/bridge/config"
	"github.com/wzshiming/bridge/internal/dump"
	"github.com/wzshiming/bridge/internal/idle"
	"github.com/wzshiming/bridge/internal/netutils"
	"github.com/wzshiming/bridge/internal/pool"
	"github.com/wzshiming/bridge/internal/scheme"
	"github.com/wzshiming/hostmatcher"
	"github.com/wzshiming/permuteproxy"
)

type Bridge struct {
	logger *slog.Logger
	dump   bool
	chain  *BridgeChain
}

func NewBridge(logger *slog.Logger, dump bool) *Bridge {
	return &Bridge{
		logger: logger,
		dump:   dump,
		chain:  Default,
	}
}

func (b *Bridge) BridgeWithConfig(ctx context.Context, config config.Chain) error {
	var (
		dialer       bridge.Dialer       = Local
		listenConfig bridge.ListenConfig = Local
	)
	dial := config.Proxy[0]
	dials := config.Proxy[1:]

	if len(dials) != 0 {
		d, err := b.chain.BridgeChainWithConfig(ctx, Local, dials...)
		if err != nil {
			return err
		}
		dialer = d
	}

	// No listener is set, use stdio.
	if len(config.Bind) == 0 {
		var raw io.ReadWriteCloser = struct {
			io.ReadCloser
			io.Writer
		}{
			ReadCloser: io.NopCloser(os.Stdin),
			Writer:     os.Stdout,
		}

		if b.dump {
			raw = dump.NewDumpReadWriteCloser(raw, true, "STDIO", strings.Join(dial.LB, "|"))
		}

		return step(ctx, dialer, raw, dial.LB)
	}

	var allow hostmatcher.Matcher
	if len(config.Allow) != 0 {
		allow = hostmatcher.NewMatcher(config.Allow)
	}

	listen := config.Bind[0]
	listens := config.Bind[1:]

	if len(listens) != 0 {
		d, err := b.chain.BridgeChainWithConfig(ctx, Local, listens...)
		if err != nil {
			return err
		}
		l, ok := d.(bridge.ListenConfig)
		if !ok || l == nil {
			return fmt.Errorf("the last proxy %T could not listen", d)
		}
		listenConfig = l
	}

	if len(dial.LB) != 0 && dial.LB[0] == "-" {
		return b.bridgeProxy(ctx, listenConfig, dialer, config.IdleTimeout, listen.LB, allow)
	} else {
		return b.bridgeStream(ctx, listenConfig, dialer, config.IdleTimeout, listen.LB, dial.LB, allow)
	}
}

func (b *Bridge) Bridge(ctx context.Context, listens, dials []string) error {
	conf, err := config.LoadConfigWithArgs(listens, dials)
	if err != nil {
		return err
	}
	return b.BridgeWithConfig(ctx, conf[0])
}

func (b *Bridge) bridgeStream(ctx context.Context, listenConfig bridge.ListenConfig, dialer bridge.Dialer, idleTimeout time.Duration, listens []string, dials []string, allow hostmatcher.Matcher) error {
	wg := sync.WaitGroup{}

	listeners := make([]net.Listener, len(listens))
	for i, l := range listens {
		wg.Add(1)
		go func(i int, l string) {
			defer wg.Done()

			network, listen, ok := scheme.SplitSchemeAddr(l)
			if !ok {
				b.logger.Error("unsupported protocol format", "address", l)
				return
			}
			listener, err := netutils.Listen(ctx, listenConfig, network, listen)
			if err != nil {
				b.logger.Error("Listen", "err", err)
				return
			}
			listeners[i] = listener

			defer func() {
				b.logger.Info("Close listener", "listen", l)
				listeners[i].Close()
			}()

			backoff := time.Second / 10
		loop:
			for ctx.Err() == nil {
				raw, err := listener.Accept()
				if err != nil {
					if ignoreClosedErr(err) != nil {
						b.logger.Error("Accept", "err", err)
					}

					for ctx.Err() == nil {
						backoff <<= 1
						if backoff > time.Second*30 {
							backoff = time.Second * 30
						}
						b.logger.Info("Relisten", "backoff", backoff)
						time.Sleep(backoff)

						network, listen, ok := scheme.SplitSchemeAddr(l)
						if !ok {
							b.logger.Error("unsupported protocol", "protocol", l)
							return
						}
						listener, err = netutils.Listen(ctx, listenConfig, network, listen)
						if err == nil {
							listeners[i].Close()
							listeners[i] = listener
							continue loop
						}
						b.logger.Error("Relisten", "err", err)
					}
					return
				}

				if allow != nil {
					host, _, err := net.SplitHostPort(raw.RemoteAddr().String())
					if err != nil {
						b.logger.Error("SplitHostPort", "err", err)
						raw.Close()
						continue
					}
					if !allow.Match(host) {
						b.logger.Warn("connection from remote address not in allow", "remote_addr", raw.RemoteAddr().String())
						raw.Close()
						continue
					}
				}

				if b.dump {
					raw = dump.NewDumpConn(raw, true, raw.RemoteAddr().String(), strings.Join(dials, "|"))
				}
				if idleTimeout != 0 {
					raw = idle.NewIdleConn(raw, idleTimeout)
				}
				backoff = time.Second / 10
				go b.stepIgnoreErr(ctx, dialer, raw, dials)
			}
		}(i, l)
	}
	wg.Wait()
	return nil
}

func (b *Bridge) bridgeProxy(ctx context.Context, listenConfig bridge.ListenConfig, dialer bridge.Dialer, idleTimeout time.Duration, listens []string, allow hostmatcher.Matcher) error {
	chains, labels, err := proxyServers(listens)
	if err != nil {
		return err
	}

	wg := sync.WaitGroup{}
	for i, c := range chains {
		wg.Add(1)
		go func(listen string, c permuteproxy.Chain) {
			defer wg.Done()
			network, host := c.Endpoint.Network, c.Endpoint.Address

			// The server takes connections from bridge's accept loop, so relistening keeps those it serves.
			conns := newConnListener(listenAddr{network, host})
			defer conns.Close()
			srv, err := permuteproxy.ServerEngine{
				Base: permuteproxy.NetworkFuncs{ListenFunc: func(context.Context, string, string) (net.Listener, error) {
					return conns, nil
				}},
				Upstream: base{dialer},
			}.Server(c)
			if err != nil {
				b.logger.Error("Server", "err", err)
				return
			}
			defer srv.Close()
			go func() {
				if err := srv.Run(ctx); err != nil {
					b.logger.Error("Serve", "err", err)
				}
			}()

			listener, err := netutils.Listen(ctx, listenConfig, network, host)
			if err != nil {
				b.logger.Error("Listen", "err", err)
				return
			}
			defer func() {
				b.logger.Info("Close listener", "listen", host)
				listener.Close()
			}()
			stop := context.AfterFunc(ctx, func() { listener.Close() })
			defer stop()

			backoff := time.Second / 10
		loop:
			for ctx.Err() == nil {
				raw, err := listener.Accept()
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					if ignoreClosedErr(err) != nil {
						b.logger.Error("Accept", "err", err)
					}
					for ctx.Err() == nil {
						backoff <<= 1
						if backoff > time.Second*30 {
							backoff = time.Second * 30
						}
						b.logger.Info("Relisten", "backoff", backoff)
						time.Sleep(backoff)

						next, err := netutils.Listen(ctx, listenConfig, network, host)
						if err == nil {
							listener.Close()
							listener = next
							continue loop
						}
						b.logger.Error("Relisten", "err", err)
					}
					return
				}

				if allow != nil {
					host, _, err := net.SplitHostPort(raw.RemoteAddr().String())
					if err != nil {
						b.logger.Error("SplitHostPort", "err", err)
						raw.Close()
						continue
					}
					if !allow.Match(host) {
						b.logger.Warn("connection from remote address not in allow", "remote_addr", raw.RemoteAddr().String())
						raw.Close()
						continue
					}
				}

				if b.dump {
					raw = dump.NewDumpConn(raw, true, raw.RemoteAddr().String(), logAddr(listen))
				}
				if idleTimeout != 0 {
					raw = idle.NewIdleConn(raw, idleTimeout)
				}
				backoff = time.Second / 10
				if !conns.push(ctx, raw) {
					raw.Close()
					return
				}
			}
		}(labels[i], c)
	}
	wg.Wait()
	return nil
}

// anyProtocols are the protocols any:// serves on one address.
var anyProtocols = map[string]bool{"any": true, "http": true, "socks4": true, "socks4a": true, "socks5": true, "socks5h": true, "ssh": true}

// proxyServers is the proxy server of each listen address, as any://:8080 serves http, socks4, socks5 and ssh on one port,
// and the address each is logged by. Servers any:// can stand for that listen at one address become one any:// server,
// so the list an earlier bridge wrote for a bare address, http, socks5, socks4 and ssh on one port, still loads.
func proxyServers(listens []string) ([]permuteproxy.Chain, []string, error) {
	var (
		chains []permuteproxy.Chain
		labels []string
	)
	index := map[string]int{}
	for _, l := range listens {
		c, err := permuteproxy.ParseURI(l)
		if err != nil {
			return nil, nil, err
		}
		// Bridge accepts the connections itself, so a server is served over a stream network.
		if c.Endpoint.Network == "" {
			c.Endpoint.Network = "tcp"
		}
		if err := c.Validate(); err != nil {
			return nil, nil, err
		}
		key := c.Endpoint.Network + " " + c.Endpoint.Address
		i, ok := index[key]
		if !ok {
			index[key] = len(chains)
			chains = append(chains, c)
			labels = append(labels, l)
			continue
		}
		prev := chains[i]
		if !anyServes(prev) || !anyServes(c) {
			return nil, nil, fmt.Errorf("%q and %q listen at the same address, and any:// cannot serve both", logAddr(labels[i]), logAddr(l))
		}
		if !maps.Equal(prev.Layers[0].Options, c.Layers[0].Options) {
			return nil, nil, fmt.Errorf("%q and %q listen at the same address with different credentials", logAddr(labels[i]), logAddr(l))
		}
		if prev.Layers[0].Scheme != "any" {
			prev.Layers = []permuteproxy.Layer{{Scheme: "any", Options: prev.Layers[0].Options}}
			chains[i] = prev
			// The label names the address as its servers did, without the network bridge filled in.
			labels[i] = "any" + labels[i][strings.Index(labels[i], "://"):]
		}
	}
	return chains, labels, nil
}

// anyServes reports whether c is a server any:// serves too: one of its protocols alone, with credentials for its only options.
func anyServes(c permuteproxy.Chain) bool {
	if len(c.Layers) != 1 || !anyProtocols[c.Layers[0].Scheme] {
		return false
	}
	for key := range c.Layers[0].Options {
		if key != "username" && key != "password" {
			return false
		}
	}
	return true
}

// connListener is a listener whose connections are pushed to it rather than accepted from a socket.
type connListener struct {
	addr net.Addr
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newConnListener(addr net.Addr) *connListener {
	return &connListener{addr: addr, ch: make(chan net.Conn), done: make(chan struct{})}
}

// push hands conn to Accept, reporting false once the listener or ctx is closed first.
func (l *connListener) push(ctx context.Context, conn net.Conn) bool {
	select {
	case l.ch <- conn:
		return true
	case <-l.done:
	case <-ctx.Done():
	}
	return false
}

func (l *connListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.ch:
		return conn, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *connListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *connListener) Addr() net.Addr {
	return l.addr
}

// listenAddr is the address a connListener stands for.
type listenAddr struct{ network, address string }

func (a listenAddr) Network() string { return a.network }
func (a listenAddr) String() string  { return a.address }

func ignoreClosedErr(err error) error {
	if err != nil && err != io.EOF && err != io.ErrClosedPipe && !netutils.IsClosedConnError(err) {
		return err
	}
	return nil
}

func (b *Bridge) stepIgnoreErr(ctx context.Context, dialer bridge.Dialer, raw io.ReadWriteCloser, dials []string) {
	err := step(ctx, dialer, raw, dials)
	if ignoreClosedErr(err) != nil {
		b.logger.Error("Step", "err", err)
	}
}

func step(ctx context.Context, dialer bridge.Dialer, raw io.ReadWriteCloser, dials []string) error {
	defer raw.Close()

	dial := dials[0]
	if len(dials) > 1 {
		dial = dials[rand.Int()%len(dials)]
	}
	network, address, ok := scheme.SplitSchemeAddr(dial)
	if !ok {
		return fmt.Errorf("unsupported protocol format %q", address)
	}

	conn, err := netutils.Dial(ctx, dialer, network, address)
	if err != nil {
		return err
	}
	buf1 := pool.Bytes.Get()
	buf2 := pool.Bytes.Get()
	defer func() {
		pool.Bytes.Put(buf1)
		pool.Bytes.Put(buf2)
	}()
	return tunnel(conn, raw, buf1, buf2)
}

// tunnel copies both ways between c1 and c2 until one way ends, then closes both.
func tunnel(c1, c2 io.ReadWriteCloser, buf1, buf2 []byte) error {
	errCh := make(chan error, 2)
	go func() {
		_, err := io.CopyBuffer(c1, c2, buf1)
		errCh <- err
	}()
	go func() {
		_, err := io.CopyBuffer(c2, c1, buf2)
		errCh <- err
	}()
	err := <-errCh
	c1.Close()
	c2.Close()
	return err
}

func ShowChainWithConfig(config config.Chain) string {
	dials := make([]string, 0, len(config.Proxy))
	listens := make([]string, 0, len(config.Bind))
	for _, proxy := range config.Proxy {
		dials = append(dials, strings.Join(proxy.LB, "|"))
	}
	for _, bind := range config.Bind {
		listens = append(listens, strings.Join(bind.LB, "|"))
	}
	return ShowChain(dials, listens)
}

func ShowChain(dials, listens []string) string {
	dials = removeUserInfo(dials)
	listens = reverse(removeUserInfo(listens))

	if len(listens) == 0 {
		return fmt.Sprintln("DIAL", strings.Join(dials, " <- "), "<- LOCAL <- STDIO")
	}
	return fmt.Sprintln("DIAL", strings.Join(dials, " <- "), "<- LOCAL <-", strings.Join(listens, " <- "), "LISTEN")
}

func removeUserInfo(addresses []string) []string {
	addresses = stringsClone(addresses)
	for i := 0; i != len(addresses); i++ {
		address := strings.Split(addresses[i], "|")
		for j := 0; j != len(address); j++ {
			sch, addr, ok := scheme.SplitSchemeAddr(address[j])
			if !ok {
				continue
			}
			p, ok := scheme.JoinSchemeAddr(sch, addr)
			if !ok {
				continue
			}
			address[j] = p
		}
		addresses[i] = strings.Join(address, "|")
	}
	for i := 0; i != len(addresses); i++ {
		addresses[i] = strconv.Quote(addresses[i])
	}
	return addresses
}

func stringsClone(s []string) []string {
	n := make([]string, len(s))
	copy(n, s)
	return n
}

func reverse(s []string) []string {
	if len(s) < 2 {
		return s
	}
	for i := 0; i != len(s)/2; i++ {
		s[i], s[len(s)-1] = s[len(s)-1], s[i]
	}
	return s
}
