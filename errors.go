package bridge

import (
	"errors"
	"net"
	"strings"
)

// IsClosedConnError reports whether err comes from using a network connection that is closed. It also matches
// net.ErrClosed by its text, for an error that carries it without wrapping it, such as one formatted with %v rather
// than %w, and on Windows a read of a connection the peer reset or aborted, which is how Windows reports some of them.
func IsClosedConnError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, net.ErrClosed) || strings.Contains(strings.ToLower(err.Error()), net.ErrClosed.Error()) {
		return true
	}
	return isConnResetOnRead(err)
}
