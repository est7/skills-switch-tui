//go:build windows

package atomicfile

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func canonicalizeExisting(evaluated string) (string, string, bool, error) {
	clean := filepath.Clean(evaluated)
	utf16Path, err := windows.UTF16PtrFromString(clean)
	if err != nil {
		return "", "", false, err
	}
	shareMode := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	handle, err := windows.CreateFile(
		utf16Path,
		0,
		shareMode,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return clean, "", true, nil
	}
	defer windows.CloseHandle(handle)

	finalPath, err := windowsFinalPath(handle)
	if err != nil {
		return clean, "", true, nil
	}
	return filepath.Clean(stripWindowsExtendedPrefix(finalPath)), "", true, nil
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

func foldMissingRoot(path string) string {
	return strings.ToLower(path)
}
