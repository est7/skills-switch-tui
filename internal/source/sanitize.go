package source

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// ErrAuthRequired marks a Git subprocess failure caused by missing or rejected
// upstream authentication so CLI callers map it to ExitAuth (3).
var ErrAuthRequired = errors.New("git authentication required")

var (
	inlineURLPattern      = regexp.MustCompile(`(?i)\b(?:https?|ssh|git|ftps?)://[^\s'"<>]+`)
	inlineUserPassPattern = regexp.MustCompile(`\b([^:\s@/'"]+):([^:\s@/'"]+)@([A-Za-z0-9._-]+(?::[0-9]+)?(?:/|:))`)
)

// SanitizeURL strips embedded credentials (userinfo), query strings, and
// fragments from a repository URL for safe presentation in logs, errors, and
// machine output. Authorized Git transports still receive the caller's original
// URL verbatim.
func SanitizeURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}
	if strings.Contains(trimmed, "://") {
		if !strings.ContainsAny(trimmed, " \t\r\n") {
			if parsed, err := url.Parse(trimmed); err == nil && parsed.Host != "" && !strings.Contains(parsed.Host, "@") {
				parsed.User = nil
				parsed.RawQuery = ""
				parsed.Fragment = ""
				return parsed.String()
			}
		}
		// Fail closed on malformed or whitespace-containing scheme URLs so
		// password fragments containing extra '@' or spaces can never survive.
		return "<redacted-url>"
	}
	// Strip user:pass@ in SCP-style remotes while keeping harmless git@host:path.
	if before, after, ok := strings.Cut(trimmed, "@"); ok && strings.Contains(before, ":") && !strings.ContainsAny(before, "/\\") {
		if strings.ContainsAny(trimmed, " \t\r\n") || strings.Contains(after, "@") {
			return "<redacted-url>"
		}
		return after
	}
	return raw
}

// SanitizeOutput removes embedded URL userinfo/query/fragment tokens and
// user:pass@ credentials from Git subprocess diagnostics.
func SanitizeOutput(s string) string {
	if s == "" {
		return ""
	}
	s = inlineURLPattern.ReplaceAllStringFunc(s, func(match string) string {
		// Preserve trailing sentence punctuation that is not part of the URL.
		trimmed := strings.TrimRight(match, ".,;:)")
		suffix := match[len(trimmed):]
		return SanitizeURL(trimmed) + suffix
	})
	s = inlineUserPassPattern.ReplaceAllString(s, "$3")
	return s
}

func sanitizeGitArgs(args []string) []string {
	out := make([]string, len(args))
	for i, arg := range args {
		if strings.Contains(arg, "://") || strings.Contains(arg, "@") {
			out[i] = SanitizeURL(arg)
		} else {
			out[i] = arg
		}
	}
	return out
}

func isGitAuthFailure(output string) bool {
	lower := strings.ToLower(output)
	for _, needle := range []string{
		"authentication failed",
		"could not read username",
		"could not read password",
		"terminal prompts disabled",
		"permission denied (publickey",
		"permission denied (keyboard-interactive",
		"invalid username or token",
		"invalid username or password",
		"http basic: access denied",
		"the requested url returned error: 401",
		"the requested url returned error: 403",
		"remote: unauthorized",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}
