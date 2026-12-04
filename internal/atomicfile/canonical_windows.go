//go:build windows

package atomicfile

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

type fileCaseSensitiveInfo struct {
	Flags uint32
}

type fileBasicInfo struct {
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangeTime     int64
	FileAttributes uint32
	_              uint32
}

func canonicalizeExisting(evaluated string) (string, string, bool, error) {
	clean := filepath.Clean(evaluated)
	handle, err := openWindowsMetadataHandle(clean)
	if err != nil {
		return "", "", false, err
	}
	defer windows.CloseHandle(handle)

	finalPath, err := windowsFinalPath(handle)
	if err != nil {
		return "", "", false, fmt.Errorf("resolve final path for %s: %w", clean, err)
	}
	exact := filepath.Clean(stripWindowsExtendedPrefix(finalPath))

	dirHandle := handle
	dirPath := exact
	var fileInfo windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &fileInfo); err != nil {
		return "", "", false, err
	}
	if fileInfo.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		parent := filepath.Dir(exact)
		if parent == exact {
			return "", "", false, fmt.Errorf("non-directory path %s has no parent directory", exact)
		}
		parentHandle, err := openWindowsMetadataHandle(parent)
		if err != nil {
			return "", "", false, err
		}
		defer windows.CloseHandle(parentHandle)
		dirHandle = parentHandle
		dirPath = parent
	}

	caseInsensitive, err := windowsDirCaseInsensitive(dirHandle)
	if err != nil {
		return "", "", false, err
	}
	if !caseInsensitive {
		return exact, "", false, nil
	}

	foldPrefix, err := windowsCaseFoldPrefix(dirPath)
	if err != nil {
		return "", "", false, err
	}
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

func windowsDirCaseInsensitive(handle windows.Handle) (bool, error) {
	var info fileCaseSensitiveInfo
	err := windows.GetFileInformationByHandleEx(
		handle,
		windows.FileCaseSensitiveInfo,
		(*byte)(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		unsupported, probeErr := probeCaseSensitiveInfoUnsupported(handle, err)
		if unsupported {
			return true, nil
		}
		return false, probeErr
	}
	return info.Flags&windows.FILE_CS_FLAG_CASE_SENSITIVE_DIR == 0, nil
}

func probeCaseSensitiveInfoUnsupported(handle windows.Handle, err error) (bool, error) {
	if errors.Is(err, windows.ERROR_NOT_SUPPORTED) ||
		errors.Is(err, windows.ERROR_INVALID_FUNCTION) ||
		errors.Is(err, windows.ERROR_CALL_NOT_IMPLEMENTED) {
		return true, nil
	}
	// Older Windows versions (pre-1803) and some filesystems return
	// ERROR_INVALID_PARAMETER for unknown FileCaseSensitiveInfo class; probe a
	// universal info class on the same handle to confirm the handle itself is valid.
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		var basic fileBasicInfo
		if basicErr := windows.GetFileInformationByHandleEx(
			handle,
			windows.FileBasicInfo,
			(*byte)(unsafe.Pointer(&basic)),
			uint32(unsafe.Sizeof(basic)),
		); basicErr != nil {
			return false, fmt.Errorf("query FileCaseSensitiveInfo (%w); probe FileBasicInfo (%w)", err, basicErr)
		}
		return true, nil
	}
	return false, err
}

// windowsCaseFoldPrefix walks ancestors of a case-insensitive directory to find
// the top of its contiguous case-insensitive subtree beneath the deepest
// case-sensitive parent directory, preserving that parent's immediate child name
// casing while folding descendants beneath it.
func windowsCaseFoldPrefix(dirPath string) (string, error) {
	return caseFoldPrefix(dirPath, filepath.Dir, func(dir string) (bool, error) {
		handle, err := openWindowsMetadataHandle(dir)
		if err != nil {
			return false, err
		}
		defer windows.CloseHandle(handle)
		return windowsDirCaseInsensitive(handle)
	})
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
