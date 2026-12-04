package atomicfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const maxSymlinkHops = 64

type resolvedPath struct {
	real          string
	canonical     string
	hops          []string
	traversedDirs []string
	existed       bool
	trailingSep   bool
}

// ChainTrace describes the resolved regular-file path together with every
// deduplicated symlink hop and intermediate directory traversed along the chain.
type ChainTrace struct {
	Resolved      string
	Hops          []string
	TraversedDirs []string
}

// EvalPath resolves symlinks in both parent directories and the final path
// component (including dangling symlinks and non-existent tails), returning the
// real path with exact on-disk casing for existing components. Unlike Resolve,
// EvalPath accepts directories as well as regular files and not-yet-created
// paths.
func EvalPath(path string) (string, error) {
	resolved, _, err := EvalChain(path)
	return resolved, err
}

// EvalChain resolves symlinks in both parent directories and the final path
// component (including dangling symlinks and non-existent tails), returning the
// real path with exact on-disk casing for existing components together with
// every deduplicated symlink hop traversed along the chain.
func EvalChain(path string) (resolved string, hops []string, err error) {
	r, err := resolvePath(path)
	if err != nil {
		return "", nil, err
	}
	return r.real, r.hops, nil
}

// ResolveChain follows symlinks in both parent directories and the final path
// component to the regular file a write must replace, returning the final
// resolved path together with every deduplicated symlink hop traversed along
// the chain. Like Resolve, ResolveChain rejects trailing path separators and
// existing non-regular files.
func ResolveChain(path string) (resolved string, hops []string, err error) {
	trace, err := ResolveTrace(path)
	if err != nil {
		return "", nil, err
	}
	return trace.Resolved, trace.Hops, nil
}

// ResolveTrace follows symlinks in both parent directories and the final path
// component to the regular file a write must replace, returning the final
// resolved path together with every deduplicated symlink hop and intermediate
// directory pushed onto the resolved prefix along the chain (including ordinary
// directories popped by ".."). Like Resolve, ResolveTrace rejects trailing path
// separators and existing non-regular files.
func ResolveTrace(path string) (ChainTrace, error) {
	r, err := resolvePath(path)
	if err != nil {
		return ChainTrace{}, err
	}
	if r.trailingSep {
		return ChainTrace{}, fmt.Errorf("config path is not a regular file: %s", r.real)
	}
	if !r.existed {
		return ChainTrace{
			Resolved:      r.real,
			Hops:          r.hops,
			TraversedDirs: r.traversedDirs,
		}, nil
	}
	info, err := os.Lstat(r.real)
	if errors.Is(err, os.ErrNotExist) {
		return ChainTrace{
			Resolved:      r.real,
			Hops:          r.hops,
			TraversedDirs: r.traversedDirs,
		}, nil
	}
	if err != nil {
		return ChainTrace{}, err
	}
	if !info.Mode().IsRegular() {
		return ChainTrace{}, fmt.Errorf("config path is not a regular file: %s", r.real)
	}
	return ChainTrace{
		Resolved:      r.real,
		Hops:          r.hops,
		TraversedDirs: r.traversedDirs,
	}, nil
}

// CanonicalPath resolves path to a stable canonical identity suitable for
// deduplicating lock keys and comparing target paths across parent symlinks,
// leaf symlinks (including dangling links), and case-insensitive filesystems.
// Unlike Resolve, CanonicalPath accepts directories as well as files and
// not-yet-created paths.
func CanonicalPath(path string) (string, error) {
	resolved, err := resolvePath(path)
	if err != nil {
		return "", err
	}
	return resolved.canonical, nil
}

// resolvePath walks path segment-by-segment from the filesystem root without
// pre-cleaning ".." across unexpanded symlinks, so intermediate symlinks
// (including dangling ones) are expanded before ".." pops from the resolved
// prefix, and traversal ("." or "..") across non-existent tail segments fails
// with os.ErrNotExist. A trailing path separator requires any existing target
// to be a directory.
func resolvePath(path string) (resolvedPath, error) {
	if path == "" {
		return resolvedPath{}, errors.New("path must not be empty")
	}
	absRaw, err := rawAbsPath(path)
	if err != nil {
		return resolvedPath{}, err
	}

	dest, parts, trailingSep := splitVolumeAndRawSegments(absRaw)
	volLen := len(dest)
	var tail []string
	var hops []string
	hopSeen := make(map[string]bool)
	var traversedDirs []string
	dirSeen := make(map[string]bool)
	hopCount := 0
	seen := make(map[string]bool)

	for i := 0; i < len(parts); {
		seg := parts[i]
		if len(tail) > 0 {
			if seg == "." || seg == ".." {
				return resolvedPath{}, fmt.Errorf("%w: %s", os.ErrNotExist, path)
			}
			tail = append(tail, seg)
			i++
			continue
		}

		if seg == "." {
			i++
			continue
		}
		if seg == ".." {
			dest = popSegmentAboveRoot(dest, volLen)
			i++
			continue
		}

		nextDest := dest
		if len(nextDest) > volLen {
			nextDest += string(filepath.Separator)
		}
		nextDest += seg

		info, lstatErr := os.Lstat(nextDest)
		if errors.Is(lstatErr, os.ErrNotExist) {
			tail = append(tail, seg)
			i++
			continue
		}
		if lstatErr != nil {
			return resolvedPath{}, lstatErr
		}

		if info.Mode()&os.ModeSymlink != 0 {
			hopCount++
			if hopCount > maxSymlinkHops {
				return resolvedPath{}, fmt.Errorf("symlink chain exceeds %d links: %s", maxSymlinkHops, path)
			}
			loopKey := nextDest + "\x00" + strings.Join(parts[i+1:], "\x00")
			if seen[loopKey] {
				return resolvedPath{}, fmt.Errorf("symlink loop at %s", nextDest)
			}
			seen[loopKey] = true

			target, readErr := os.Readlink(nextDest)
			if readErr != nil {
				return resolvedPath{}, readErr
			}
			if target == "" {
				return resolvedPath{}, fmt.Errorf("empty symlink target at %s", nextDest)
			}
			if !hopSeen[nextDest] {
				hopSeen[nextDest] = true
				hops = append(hops, nextDest)
			}
			isLast := i+1 == len(parts)
			if isAbsoluteSymlinkTarget(target) {
				newPrefix, targetSegs, targetTrailingSep := splitVolumeAndRawSegments(target)
				if os.PathSeparator == '\\' && filepath.VolumeName(target) == "" {
					newPrefix = filepath.VolumeName(dest) + newPrefix
				}
				dest = newPrefix
				volLen = len(dest)
				parts = concatSegments(targetSegs, parts[i+1:])
				if isLast && targetTrailingSep {
					trailingSep = true
				}
			} else {
				_, targetSegs, targetTrailingSep := splitVolumeAndRawSegments(target)
				parts = concatSegments(targetSegs, parts[i+1:])
				if isLast && targetTrailingSep {
					trailingSep = true
				}
			}
			i = 0
			continue
		}

		if !info.IsDir() {
			if i+1 < len(parts) {
				return resolvedPath{}, fmt.Errorf("%s exists and is not a directory", nextDest)
			}
		} else if !dirSeen[nextDest] {
			dirSeen[nextDest] = true
			traversedDirs = append(traversedDirs, nextDest)
		}
		dest = nextDest
		i++
	}

	exact, foldPrefix, caseInsensitive, err := canonicalizeExisting(dest)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && len(dest) == volLen {
			realFull := joinForwardTail(dest, tail)
			return resolvedPath{
				real:          realFull,
				canonical:     foldMissingRoot(realFull),
				hops:          hops,
				traversedDirs: traversedDirs,
				existed:       false,
				trailingSep:   trailingSep,
			}, nil
		}
		return resolvedPath{}, err
	}
	if len(tail) > 0 || trailingSep {
		info, statErr := os.Stat(exact)
		if statErr != nil {
			return resolvedPath{}, statErr
		}
		if !info.IsDir() {
			return resolvedPath{}, fmt.Errorf("%s exists and is not a directory", exact)
		}
	}
	realFull := joinForwardTail(exact, tail)
	canonicalFull := realFull
	if caseInsensitive {
		canonicalFull = foldPathCase(realFull, foldPrefix)
	}
	return resolvedPath{
		real:          realFull,
		canonical:     canonicalFull,
		hops:          hops,
		traversedDirs: traversedDirs,
		existed:       len(tail) == 0,
		trailingSep:   trailingSep,
	}, nil
}

func rawAbsPath(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	vol := filepath.VolumeName(path)
	if vol == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		if len(path) > 0 && os.IsPathSeparator(path[0]) {
			return filepath.VolumeName(wd) + path, nil
		}
		if len(wd) > 0 && os.IsPathSeparator(wd[len(wd)-1]) {
			return wd + path, nil
		}
		return wd + string(filepath.Separator) + path, nil
	}
	base, err := filepath.Abs(vol + ".")
	if err != nil {
		return "", err
	}
	rest := path[len(vol):]
	if len(base) > 0 && os.IsPathSeparator(base[len(base)-1]) {
		return base + rest, nil
	}
	return base + string(filepath.Separator) + rest, nil
}

func splitVolumeAndRawSegments(rawPath string) (string, []string, bool) {
	volLen := len(filepath.VolumeName(rawPath))
	if volLen < len(rawPath) && os.IsPathSeparator(rawPath[volLen]) {
		volLen++
	}
	prefix := rawPath[:volLen]
	if os.PathSeparator == '\\' && prefix != "" {
		prefix = strings.ReplaceAll(prefix, "/", `\`)
	}
	rest := rawPath[volLen:]
	trailingSep := len(rest) > 0 && os.IsPathSeparator(rawPath[len(rawPath)-1])
	var segs []string
	for start := 0; start < len(rest); {
		for start < len(rest) && os.IsPathSeparator(rest[start]) {
			start++
		}
		end := start
		for end < len(rest) && !os.IsPathSeparator(rest[end]) {
			end++
		}
		if end > start {
			segs = append(segs, rest[start:end])
		}
		start = end
	}
	return prefix, segs, trailingSep
}

func isAbsoluteSymlinkTarget(target string) bool {
	if filepath.IsAbs(target) {
		return true
	}
	return os.PathSeparator == '\\' && len(target) > 0 && os.IsPathSeparator(target[0])
}

func popSegmentAboveRoot(dest string, volLen int) string {
	if len(dest) <= volLen {
		return dest
	}
	r := len(dest) - 1
	for ; r >= volLen; r-- {
		if os.IsPathSeparator(dest[r]) {
			break
		}
	}
	if r < volLen {
		return dest[:volLen]
	}
	return dest[:r]
}

func concatSegments(head, tail []string) []string {
	merged := make([]string, 0, len(head)+len(tail))
	merged = append(merged, head...)
	merged = append(merged, tail...)
	return merged
}

func joinForwardTail(base string, tail []string) string {
	if len(tail) == 0 {
		return filepath.Clean(base)
	}
	parts := make([]string, 0, 1+len(tail))
	parts = append(parts, base)
	parts = append(parts, tail...)
	return filepath.Join(parts...)
}

func foldPathCase(path, mountPrefix string) string {
	return foldPathCaseWithSep(path, mountPrefix, string(filepath.Separator))
}

func foldPathCaseWithSep(path, mountPrefix, sep string) string {
	if mountPrefix != "" && mountPrefix != sep {
		if path == mountPrefix {
			return path
		}
		prefix := mountPrefix
		if !strings.HasSuffix(prefix, sep) {
			prefix += sep
		}
		if strings.HasPrefix(path, prefix) {
			return mountPrefix + strings.ToLower(path[len(mountPrefix):])
		}
	}
	return strings.ToLower(path)
}

// caseFoldPrefix walks ancestors of a case-insensitive directory to find the
// top of its contiguous case-insensitive subtree beneath the deepest
// case-sensitive ancestor. Components up to and including the returned prefix
// retain their exact on-disk casing; descendants beneath it are folded.
func caseFoldPrefix(dirPath string, parentFn func(string) string, isCaseInsensitive func(string) (bool, error)) (string, error) {
	cur := parentFn(dirPath)
	for cur != "" && cur != dirPath {
		caseInsensitive, err := isCaseInsensitive(cur)
		if err != nil {
			return "", err
		}
		if !caseInsensitive {
			return dirPath, nil
		}
		next := parentFn(cur)
		if next == cur {
			break
		}
		dirPath = cur
		cur = next
	}
	return "", nil
}
