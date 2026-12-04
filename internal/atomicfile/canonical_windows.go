//go:build windows

package atomicfile

import (
	"errors"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

type fileCaseSensitiveInfo struct {
	Flags uint32
}

func canonicalizeExisting(evaluated string) (string, string, bool, error) {
	clean := filepath.Clean(evaluated)
	handle, err := openWindowsMetadataHandle(clean)
	if err != nil {
		return clean, "", true, nil
	}
	defer windows.CloseHandle(handle)

	exact := clean
	if finalPath, err := windowsFinalPath(handle); err == nil {
		exact = filepath.Clean(stripWindowsExtendedPrefix(finalPath))
	}

	dirHandle := handle
	dirPath := exact
	var fileInfo windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &fileInfo); err != nil || fileInfo.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		parent := filepath.Dir(exact)
		if parent == exact {
			return exact, "", true, nil
		}
		parentHandle, err := openWindowsMetadataHandle(parent)
		if err != nil {
			return exact, "", true, nil
		}
		defer windows.CloseHandle(parentHandle)
		dirHandle = parentHandle
		dirPath = parent
	}

	caseInsensitive, unsupported, err := windowsDirCaseInsensitive(dirHandle)
	if err != nil {
		if unsupported {
			return exact, "", true, nil
		}
		return "", "", false, err
	}
	if !caseInsensitive {
		return exact, "", false, nil
	}

	foldPrefix := windowsCaseFoldPrefix(dirPath)
	return exact, foldPrefix, true, nil
}

func openWindowsMetadataHandle(path string) (windows.Handle, error) {
	utf16Path, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	shareMode := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	return windows.CreateFile(
		utf16Path,
		0,
		shareMode,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
}

func windowsDirCaseInsensitive(handle windows.Handle) (caseInsensitive bool, unsupported bool, err error) {
	var info fileCaseSensitiveInfo
	err = windows.GetFileInformationByHandleEx(
		handle,
		windows.FileCaseSensitiveInfo,
		(*byte)(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		if isCaseSensitiveInfoUnsupported(err) {
			return true, true, err
		}
		return false, false, err
	}
	return info.Flags&windows.FILE_CS_FLAG_CASE_SENSITIVE_DIR == 0, false, nil
}

func isCaseSensitiveInfoUnsupported(err error) bool {
	return errors.Is(err, windows.ERROR_NOT_SUPPORTED) ||
		errors.Is(err, windows.ERROR_INVALID_FUNCTION) ||
		errors.Is(err, windows.ERROR_CALL_NOT_IMPLEMENTED)
}

// windowsCaseFoldPrefix walks ancestors of a case-insensitive directory to find
// the deepest case-sensitive parent directory, so foldPathCase only lowercases
// the case-insensitive subtree beneath it.
func windowsCaseFoldPrefix(dirPath string) string {
	for cur := filepath.Dir(dirPath); cur != "" && cur != dirPath; {
		handle, err := openWindowsMetadataHandle(cur)
		if err != nil {
			return ""
		}
		caseInsensitive, unsupported, infoErr := windowsDirCaseInsensitive(handle)
		_ = windows.CloseHandle(handle)
		if infoErr != nil && !unsupported {
			return ""
		}
		if !caseInsensitive {
			if strings.HasSuffix(cur, string(filepath.Separator)) {
				return ""
			}
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		dirPath = cur
		cur = parent
	}
	return ""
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
