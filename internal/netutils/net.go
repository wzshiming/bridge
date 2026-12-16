package netutils

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/wzshiming/bridge"
)

var ErrServerClosed = errors.New("server closed")

// IsServerClosedError reports whether err is an error from server closed.
func IsServerClosedError(err error) bool {
	if err == nil {
		return false
	}

	if err == http.ErrServerClosed || err == ErrServerClosed || strings.Contains(strings.ToLower(err.Error()), ErrServerClosed.Error()) {
		return true
	}

	return false
}

var ErrClosedConn = errors.New("use of closed network connection")

var ErrAcceptTimeout = errors.New("i/o timeout")

// IsAcceptTimeoutError reports whether err is an error from use of a accept timeout.
func IsAcceptTimeoutError(err error) bool {
	if err == nil {
		return false
	}

	if err == ErrAcceptTimeout || strings.Contains(err.Error(), ErrAcceptTimeout.Error()) {
		return true
	}

	if oe, ok := err.(*net.OpError); ok && oe.Op == "accept" {
		return IsAcceptTimeoutError(oe.Err)
	}

	return false
}

// Dial dials through dialer, beside the networks it knows the in-process virtual one.
func Dial(ctx context.Context, dialer bridge.Dialer, network, address string) (net.Conn, error) {
	if network == "virtual" {
		return virtualNetwork.DialContext(ctx, "tcp", address)
	}
	return dialer.DialContext(ctx, network, address)
}

// Listen listens through listener as Dial dials.
func Listen(ctx context.Context, listener bridge.ListenConfig, network, address string) (net.Listener, error) {
	if network == "virtual" {
		return virtualNetwork.Listen(ctx, "tcp", address)
	}
	return listener.Listen(ctx, network, address)
}
