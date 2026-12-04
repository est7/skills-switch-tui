//go:build darwin

package atomicfile

import (
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// Darwin <sys/unistd.h> _PC_CASE_SENSITIVE and <sys/param.h> MAXPATHLEN.
	darwinPCCaseSensitive = 11
	darwinMaxPathLen      = 1024
)

func canonicalizeExisting(evaluated string) (string, string, bool, error) {
	clean := filepath.Clean(evaluated)
	fd, err := unix.Open(clean, unix.O_EVTONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		// Special files such as UNIX domain sockets reject O_EVTONLY with
		// EOPNOTSUPP. Fall back to querying the parent directory so metadata
		// canonicalization still succeeds and Resolve can report non-regular.
		parent := filepath.Dir(clean)
		if parent == clean {
			return clean, "", false, nil
		}
		parentExact, foldPrefix, caseInsensitive, parentErr := canonicalizeExisting(parent)
		if parentErr != nil {
			return "", "", false, err
		}
		return filepath.Join(parentExact, filepath.Base(clean)), foldPrefix, caseInsensitive, nil
	}
	defer unix.Close(fd)

	exact, err := darwinGetPath(fd)
	if err != nil {
		return "", "", false, err
	}

	caseSensitive, err := unix.Fpathconf(fd, darwinPCCaseSensitive)
	if err != nil || caseSensitive != 0 {
		return exact, "", false, nil
	}

	var statfs unix.Statfs_t
	mountPrefix := ""
	if err := unix.Fstatfs(fd, &statfs); err == nil {
		mountPrefix = filepath.Clean(unix.ByteSliceToString(statfs.Mntonname[:]))
	}
	return exact, mountPrefix, true, nil
}

func darwinGetPath(fd int) (string, error) {
	var buf [darwinMaxPathLen]byte
	var pinner runtime.Pinner
	pinner.Pin(&buf[0])
	_, err := unix.FcntlInt(uintptr(fd), unix.F_GETPATH, int(uintptr(unsafe.Pointer(&buf[0]))))
	pinner.Unpin()
	if err != nil {
		return "", err
	}
	return filepath.Clean(unix.ByteSliceToString(buf[:])), nil
}

func foldMissingRoot(path string) string {
	return path
}
