//go:build !windows

package bridge

func isConnResetOnRead(err error) bool {
	return false
}
