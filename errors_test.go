package bridge_test

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"syscall"
	"testing"

	bridgepkg "github.com/wzshiming/bridge"
)

func TestIsClosedConnError(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	_, readClosed := conn.Read(make([]byte, 1))

	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "read of a closed conn", err: readClosed, want: true},
		{name: "wrapped", err: fmt.Errorf("relay: %w", net.ErrClosed), want: true},
		{name: "formatted with %v", err: fmt.Errorf("socks5: %v", net.ErrClosed), want: true},
		{name: "nil", err: nil, want: false},
		{name: "EOF", err: io.EOF, want: false},
		{name: "deadline", err: os.ErrDeadlineExceeded, want: false},
		{name: "other", err: errors.New("connection refused"), want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := bridgepkg.IsClosedConnError(tc.err); got != tc.want {
				t.Errorf("IsClosedConnError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestIsClosedConnErrorTakesAReadThePeerResetForOneOnlyOnWindows(t *testing.T) {
	const wsaeconnaborted, wsaeconnreset = 10053, 10054
	op := func(op, call string, errno syscall.Errno) error {
		return &net.OpError{Op: op, Net: "tcp", Err: &os.SyscallError{Syscall: call, Err: errno}}
	}
	windows := runtime.GOOS == "windows"
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "read reset", err: op("read", "wsarecv", wsaeconnreset), want: windows},
		{name: "read aborted", err: op("read", "wsarecv", wsaeconnaborted), want: windows},
		{name: "read reset, wrapped", err: fmt.Errorf("relay: %w", op("read", "wsarecv", wsaeconnreset)), want: windows},
		{name: "write reset", err: op("write", "wsasend", wsaeconnreset), want: false},
		{name: "read refused", err: op("read", "wsarecv", 10061), want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := bridgepkg.IsClosedConnError(tc.err); got != tc.want {
				t.Errorf("IsClosedConnError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
