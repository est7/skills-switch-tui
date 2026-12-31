//go:build windows

package cli

import "golang.org/x/sys/windows"

// isTerminalFD reports whether fd refers to a Windows console handle.
func isTerminalFD(fd uintptr) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(fd), &mode) == nil
}
