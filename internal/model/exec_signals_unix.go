//go:build !windows

package model

import (
	"os"
	"os/signal"
	"syscall"
)

// execSignals subscribes to the two signals a handover cares about: SIGWINCH for
// resizes and SIGINT/SIGTERM for teardown. SIGTSTP is deliberately not handled:
// suspend would need the TUI to be restored first.
func execSignals() (<-chan os.Signal, func()) {
	ch := make(chan os.Signal, 8)
	signal.Notify(ch, syscall.SIGWINCH, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	return ch, func() {
		// Stop only: closing ch here could race an in-flight delivery and panic
		// with "send on closed channel". The watcher exits through its own stop
		// channel instead.
		signal.Stop(ch)
	}
}

// isWinchSignal reports whether sig is a terminal resize notification.
func isWinchSignal(sig os.Signal) bool {
	return sig == syscall.SIGWINCH
}
