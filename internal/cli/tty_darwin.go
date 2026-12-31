//go:build darwin || freebsd || openbsd || netbsd

package cli

import "golang.org/x/sys/unix"

// isTerminalFD reports whether fd refers to a real terminal using the
// TIOCGETA termios ioctl (unlike ModeCharDevice, /dev/null returns false).
func isTerminalFD(fd uintptr) bool {
	_, err := unix.IoctlGetTermios(int(fd), unix.TIOCGETA)
	return err == nil
}
