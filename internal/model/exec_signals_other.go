//go:build windows

package model

import "os"

// execSignals is a no-op on Windows: there is no SIGWINCH, and console resize is
// observed through the console API instead of signals.
func execSignals() (<-chan os.Signal, func()) {
	return nil, func() {}
}

// isWinchSignal reports whether sig is a terminal resize notification.
func isWinchSignal(os.Signal) bool { return false }
