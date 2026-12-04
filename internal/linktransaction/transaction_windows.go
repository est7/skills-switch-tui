//go:build windows

package linktransaction

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

const symbolicLinkFlagAllowUnprivilegedCreate = 0x2

func createSymlinkInParent(parent *os.Root, target, leaf string) error {
	if target == "" {
		return parent.Symlink(target, leaf)
	}
	if !isSafeSymlinkLeaf(leaf) {
		return &os.LinkError{Op: "symlink", Old: target, New: leaf, Err: os.ErrInvalid}
	}

	dirFile, err := parent.Open(".")
	if err != nil {
		return &os.LinkError{Op: "symlink", Old: target, New: leaf, Err: err}
	}
	defer func() { _ = dirFile.Close() }()

	parentInfo, err := parent.Stat(".")
	if err != nil {
		return &os.LinkError{Op: "symlink", Old: target, New: leaf, Err: err}
	}
	dirInfo, err := dirFile.Stat()
	if err != nil {
		return &os.LinkError{Op: "symlink", Old: target, New: leaf, Err: err}
	}
	if !os.SameFile(parentInfo, dirInfo) {
		return &os.LinkError{Op: "symlink", Old: target, New: leaf, Err: os.ErrInvalid}
	}

	parentFinalPath, err := windowsFinalPath(windows.Handle(dirFile.Fd()))
	if err != nil {
		return &os.LinkError{Op: "symlink", Old: target, New: leaf, Err: err}
	}

	winTarget := filepath.FromSlash(target)
	if !isWindowsDirectoryTarget(stripWindowsExtendedPrefix(parentFinalPath), winTarget) {
		_ = dirFile.Close()
		return parent.Symlink(target, leaf)
	}

	if _, lstatErr := parent.Lstat(leaf); lstatErr == nil {
		return &os.LinkError{Op: "symlink", Old: target, New: leaf, Err: os.ErrExist}
	} else if !errors.Is(lstatErr, os.ErrNotExist) {
		return &os.LinkError{Op: "symlink", Old: target, New: leaf, Err: lstatErr}
	}

	linkPath := joinWindowsFinalLeaf(parentFinalPath, leaf)
	linkPtr, err := windows.UTF16PtrFromString(linkPath)
	if err != nil {
		return &os.LinkError{Op: "symlink", Old: target, New: leaf, Err: err}
	}
	targetStr := fixLongAbsTarget(winTarget)
	targetPtr, err := windows.UTF16PtrFromString(targetStr)
	if err != nil {
		return &os.LinkError{Op: "symlink", Old: target, New: leaf, Err: err}
	}

	flags := uint32(syscall.SYMBOLIC_LINK_FLAG_DIRECTORY | symbolicLinkFlagAllowUnprivilegedCreate)
	err = syscall.CreateSymbolicLink(linkPtr, targetPtr, flags)
	if err != nil {
		// Retry without the Windows 10 1703+ unprivileged flag on older kernels.
		flags &^= symbolicLinkFlagAllowUnprivilegedCreate
		err = syscall.CreateSymbolicLink(linkPtr, targetPtr, flags)
		if err != nil {
			return &os.LinkError{Op: "symlink", Old: target, New: leaf, Err: err}
		}
	}

	// Verify the created symlink actually landed inside the pinned parent dir.
	curParentInfo, curErr := parent.Stat(".")
	_, leafErr := parent.Lstat(leaf)
	if curErr != nil || !os.SameFile(dirInfo, curParentInfo) || leafErr != nil {
		if leafErr != nil {
			_ = os.Remove(linkPath)
		}
		verifyErr := curErr
		if verifyErr == nil && leafErr != nil {
			verifyErr = leafErr
		}
		if verifyErr == nil {
			verifyErr = os.ErrInvalid
		}
		return &os.LinkError{Op: "symlink", Old: target, New: leaf, Err: verifyErr}
	}
	return nil
}

func isSafeSymlinkLeaf(leaf string) bool {
	if leaf == "" || leaf == "." || leaf == ".." {
		return false
	}
	if strings.ContainsAny(leaf, `/\:?`) {
		return false
	}
	return filepath.IsLocal(leaf)
}

func isWindowsDirectoryTarget(parentDir, winTarget string) bool {
	sourcePath, trailingSep := resolveWindowsSymlinkSource(parentDir, winTarget)
	if trailingSep {
		return true
	}
	info, err := os.Stat(sourcePath)
	return err == nil && info.IsDir()
}

func resolveWindowsSymlinkSource(parentDir, winTarget string) (sourcePath string, trailingSep bool) {
	if winTarget == "" {
		return "", false
	}
	if winTarget[len(winTarget)-1] == '\\' {
		trailingSep = true
	}
	vol := filepath.VolumeName(winTarget)
	switch {
	case vol != "":
		if !filepath.IsAbs(winTarget) {
			if full, err := syscall.FullPath(winTarget); err == nil {
				return full, trailingSep
			}
		}
		return winTarget, trailingSep
	case winTarget[0] == '\\':
		if parentVol := filepath.VolumeName(parentDir); parentVol != "" {
			return parentVol + winTarget, trailingSep
		}
		return winTarget, trailingSep
	default:
		return filepath.Join(parentDir, winTarget), trailingSep
	}
}

func joinWindowsFinalLeaf(parentFinalPath, leaf string) string {
	if strings.HasSuffix(parentFinalPath, `\`) {
		return parentFinalPath + leaf
	}
	return parentFinalPath + `\` + leaf
}

func fixLongAbsTarget(winTarget string) string {
	if len(winTarget) < 248 || !filepath.IsAbs(winTarget) {
		return winTarget
	}
	if strings.HasPrefix(winTarget, `\\?\`) || strings.HasPrefix(winTarget, `\??\`) || strings.HasPrefix(winTarget, `\\.\`) {
		return winTarget
	}
	full, err := syscall.FullPath(winTarget)
	if err != nil {
		return winTarget
	}
	if strings.HasPrefix(full, `\\`) {
		return `\\?\UNC\` + full[2:]
	}
	return `\\?\` + full
}

func windowsFinalPath(handle windows.Handle) (string, error) {
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(handle, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", err
		}
		if n < uint32(len(buf)) {
			return windows.UTF16ToString(buf[:n]), nil
		}
		buf = make([]uint16, n+1)
	}
}

func stripWindowsExtendedPrefix(path string) string {
	if strings.HasPrefix(path, `\\?\UNC\`) {
		return `\\` + path[len(`\\?\UNC\`):]
	}
	if strings.HasPrefix(path, `\\?\`) {
		return path[len(`\\?\`):]
	}
	return path
}
