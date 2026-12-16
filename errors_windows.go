package bridge

import (
	"errors"
	"net"
	"os"
	"syscall"
)

// isConnResetOnRead reports whether err is a read of a connection that the peer reset or aborted.
func isConnResetOnRead(err error) bool {
	var op *net.OpError
	if !errors.As(err, &op) || op.Op != "read" {
		return false
	}
	var sys *os.SyscallError
	if !errors.As(op.Err, &sys) || sys.Syscall != "wsarecv" {
		return false
	}
	var errno syscall.Errno
	return errors.As(sys.Err, &errno) && (errno == syscall.WSAECONNRESET || errno == syscall.WSAECONNABORTED)
}
