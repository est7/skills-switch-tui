//go:build linux

package cli

import "golang.org/x/sys/unix"

// isTerminalFD reports whether fd refers to a real terminal using the
// TCGETS termios ioctl (unlike ModeCharDevice, /dev/null returns false).
func isTerminalFD(fd uintptr) bool {
	_, err := unix.IoctlGetTermios(int(fd), unix.TCGETS)
	return err == nil
}
