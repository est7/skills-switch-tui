//go:build !windows

package linktransaction

import "os"

func createSymlinkInParent(parent *os.Root, target, leaf string) error {
	return parent.Symlink(target, leaf)
}
