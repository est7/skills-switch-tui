package hooks

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// policy.yaml is the runtime policy `hooks run` reads on every call (spec
// §3.3). Editing it never rewrites client config, so Codex hook trust
// survives every policy change. Top-level rules apply to every handler;
// `overrides` keyed `<bundle>` or `<bundle>/<handler>` refine them, the
// handler key over the bundle key over the top level, field by field.
//
//	enabled: true            # default true
//	unattended: run          # run (default) | skip
//	repos:                   # absolute path globs matched against the
//	  include: [/src/*]      # payload cwd and its ancestors; exclude wins
//	  exclude: [/src/vendor]
//	timeout: 20s             # duration or integer seconds
//	failMode: open           # open | closed
//	overrides:
//	  guard/pre-bash: {failMode: closed}

// UnattendedMode is what a handler does in an unattended run.
type UnattendedMode string

const (
	UnattendedRun  UnattendedMode = "run"
	UnattendedSkip UnattendedMode = "skip"
)

// FailMode is what the runner emits when the handler cannot complete: a
// spawn error, a timeout, or a crash.
type FailMode string

const (
	// FailOpen emits the native abstention.
	FailOpen FailMode = "open"
	// FailClosed emits the native denial; only enforcing pairs accept it.
	FailClosed FailMode = "closed"
)

// Policy is a parsed policy.yaml.
type Policy struct {
	Rules     `yaml:",inline"`
	Overrides map[string]Rules `yaml:"overrides"`
}

// Rules is one layer of policy; an unset field inherits.
type Rules struct {
	Enabled    *bool          `yaml:"enabled"`
	Unattended UnattendedMode `yaml:"unattended"`
	Repos      *RepoScope     `yaml:"repos"`
	Timeout    *Timeout       `yaml:"timeout"`
	FailMode   FailMode       `yaml:"failMode"`
}

// RepoScope limits a handler to the repositories whose payload cwd matches.
type RepoScope struct {
	Include []string `yaml:"include"`
	Exclude []string `yaml:"exclude"`
}

// Timeout is a policy timeout: a Go duration string or integer seconds.
type Timeout struct {
	time.Duration
}

// UnmarshalYAML accepts `30s`, `1m30s`, or `30`.
func (t *Timeout) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode {
		return errors.New("timeout must be a duration or integer seconds")
	}
	var seconds int64
	if node.Tag == "!!int" && node.Decode(&seconds) == nil {
		if seconds > math.MaxInt64/int64(time.Second) || seconds < math.MinInt64/int64(time.Second) {
			return fmt.Errorf("timeout %d s is out of range", seconds)
		}
		t.Duration = time.Duration(seconds) * time.Second
		return nil
	}
	duration, err := time.ParseDuration(node.Value)
	if err != nil {
		return fmt.Errorf("timeout %q must be a duration such as 30s or integer seconds", node.Value)
	}
	t.Duration = duration
	return nil
}

// LoadPolicy reads policy.yaml. A missing file is the default policy.
func LoadPolicy(resourcesRoot string) (Policy, error) {
	data, err := os.ReadFile(PolicyPath(resourcesRoot))
	if errors.Is(err, os.ErrNotExist) {
		return Policy{}, nil
	}
	if err != nil {
		return Policy{}, err
	}
	return ParsePolicy(data)
}

// ParsePolicy parses and checks a policy.yaml document on its own; how it
// fits each bundle is ValidatePolicy's job.
func ParsePolicy(data []byte) (Policy, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var policy Policy
	if err := decoder.Decode(&policy); err != nil && !errors.Is(err, io.EOF) {
		return Policy{}, fmt.Errorf("decode %s: %w", PolicyFile, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return Policy{}, fmt.Errorf("decode %s: multiple YAML documents", PolicyFile)
	}
	problems := []error{policy.check("")}
	for _, key := range sortedKeys(policy.Overrides) {
		if _, _, err := parseOverrideKey(key); err != nil {
			problems = append(problems, err)
			continue
		}
		problems = append(problems, policy.Overrides[key].check("overrides."+key+"."))
	}
	if err := errors.Join(problems...); err != nil {
		return Policy{}, err
	}
	return policy, nil
}

func (r Rules) check(prefix string) error {
	var problems []error
	switch r.Unattended {
	case "", UnattendedRun, UnattendedSkip:
	default:
		problems = append(problems, fmt.Errorf("%sunattended must be %q or %q, not %q", prefix, UnattendedRun, UnattendedSkip, r.Unattended))
	}
	switch r.FailMode {
	case "", FailOpen, FailClosed:
	default:
		problems = append(problems, fmt.Errorf("%sfailMode must be %q or %q, not %q", prefix, FailOpen, FailClosed, r.FailMode))
	}
	if r.Timeout != nil && r.Timeout.Duration <= 0 {
		problems = append(problems, fmt.Errorf("%stimeout must be positive, not %s", prefix, r.Timeout.Duration))
	}
	if r.Repos != nil {
		for _, pattern := range append(append([]string{}, r.Repos.Include...), r.Repos.Exclude...) {
			if err := checkRepoPattern(pattern); err != nil {
				problems = append(problems, fmt.Errorf("%srepos: %w", prefix, err))
			}
		}
	}
	return errors.Join(problems...)
}

func checkRepoPattern(pattern string) error {
	if !filepath.IsAbs(pattern) {
		return fmt.Errorf("pattern %q must be an absolute path", pattern)
	}
	if _, err := filepath.Match(pattern, ""); err != nil {
		return fmt.Errorf("pattern %q: %w", pattern, err)
	}
	return nil
}

func parseOverrideKey(key string) (string, string, error) {
	bundle, handler, hasHandler := strings.Cut(key, "/")
	if !idPattern.MatchString(bundle) || (hasHandler && !idPattern.MatchString(handler)) {
		return "", "", fmt.Errorf("overrides key %q must be <bundle> or <bundle>/<handler>", key)
	}
	return bundle, handler, nil
}

// Effective is the policy in effect for one handler on one pair.
type Effective struct {
	Enabled    bool
	Unattended UnattendedMode
	Repos      RepoScope
	Timeout    time.Duration
	FailMode   FailMode
}

// Resolve layers the defaults, the top-level rules, the bundle override,
// and the handler override. failMode defaults to open, except on a pair
// with no native abstention, where it defaults to closed.
func (p Policy) Resolve(bundle, handler string, pair Pair) Effective {
	effective := Effective{Enabled: true, Unattended: UnattendedRun, Timeout: pair.DefaultTimeout(), FailMode: FailOpen}
	if !pair.Abstains() {
		effective.FailMode = FailClosed
	}
	for _, layer := range []Rules{p.Rules, p.Overrides[bundle], p.Overrides[bundle+"/"+handler]} {
		if layer.Enabled != nil {
			effective.Enabled = *layer.Enabled
		}
		if layer.Unattended != "" {
			effective.Unattended = layer.Unattended
		}
		if layer.Repos != nil {
			effective.Repos = *layer.Repos
		}
		if layer.Timeout != nil {
			effective.Timeout = layer.Timeout.Duration
		}
		if layer.FailMode != "" {
			effective.FailMode = layer.FailMode
		}
	}
	return effective
}

// Check reports why e cannot apply to pair: a skip or fail-open the pair
// cannot express, fail-closed on a pair the host does not block on, or a
// timeout outside the host's own.
func (e Effective) Check(pair Pair) error {
	var problems []error
	if !pair.Abstains() {
		if !e.Enabled {
			problems = append(problems, errors.New("enabled: false would skip, and the pair has no native abstention"))
		}
		if e.Unattended == UnattendedSkip {
			problems = append(problems, errors.New("unattended: skip would skip, and the pair has no native abstention"))
		}
		if e.Repos.scoped() {
			problems = append(problems, errors.New("repos would skip outside its scope, and the pair has no native abstention"))
		}
		if e.FailMode == FailOpen {
			problems = append(problems, errors.New("failMode: open needs a native abstention the pair does not have"))
		}
	}
	if e.FailMode == FailClosed && !pair.Enforcing() {
		problems = append(problems, errors.New("failMode: closed needs an enforcing pair; the host does not block on this event"))
	}
	if e.Timeout <= 0 {
		problems = append(problems, fmt.Errorf("timeout must be positive, not %s", e.Timeout))
	} else if limit := pair.MaxTimeout(); limit > 0 && e.Timeout > limit {
		problems = append(problems, fmt.Errorf("timeout %s does not fit inside the host's %s timeout with margin (at most %s)", e.Timeout, pair.NativeTimeout, limit))
	}
	return errors.Join(problems...)
}

// ValidatePolicy is the plan-time check: every override names a handler of
// bundles, and the effective policy fits every pair each handler binds.
func ValidatePolicy(policy Policy, bundles []Bundle) error {
	byID := make(map[string]Bundle, len(bundles))
	for _, bundle := range bundles {
		byID[bundle.ID] = bundle
	}
	var problems []error
	for _, key := range sortedKeys(policy.Overrides) {
		bundleID, handlerID, err := parseOverrideKey(key)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		bundle, ok := byID[bundleID]
		if !ok {
			problems = append(problems, fmt.Errorf("overrides.%s: no hook bundle %q", key, bundleID))
			continue
		}
		if _, ok := bundle.Handler(handlerID); handlerID != "" && !ok {
			problems = append(problems, fmt.Errorf("overrides.%s: bundle %s has no handler %q", key, bundleID, handlerID))
		}
	}
	for _, bundle := range bundles {
		for _, binding := range bundle.Bindings {
			pair := binding.Pair()
			if err := policy.Resolve(bundle.ID, binding.Handler, pair).Check(pair); err != nil {
				problems = append(problems, fmt.Errorf("%s/%s on %s %s: %w", bundle.ID, binding.Handler, binding.Adapter, binding.Event, err))
			}
		}
	}
	return errors.Join(problems...)
}

func (s RepoScope) scoped() bool {
	return len(s.Include) > 0 || len(s.Exclude) > 0
}

// Contains reports whether the canonical directory cwd is in scope: no
// exclude pattern matches it or an ancestor, and either include is empty
// or one include pattern does.
func (s RepoScope) Contains(cwd string) bool {
	for _, pattern := range s.Exclude {
		if matchesPathOrAncestor(pattern, cwd) {
			return false
		}
	}
	if len(s.Include) == 0 {
		return true
	}
	for _, pattern := range s.Include {
		if matchesPathOrAncestor(pattern, cwd) {
			return true
		}
	}
	return false
}

func matchesPathOrAncestor(pattern, path string) bool {
	pattern = canonicalPattern(pattern)
	for {
		if matched, _ := filepath.Match(pattern, path); matched {
			return true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}

// canonicalPattern resolves symlinks in the literal directories that lead
// a pattern, so /var/x matches a cwd the payload spells /private/var/x.
func canonicalPattern(pattern string) string {
	separator := string(filepath.Separator)
	segments := strings.Split(filepath.Clean(pattern), separator)
	literal := len(segments)
	for index, segment := range segments {
		if strings.ContainsAny(segment, `*?[\`) {
			literal = index
			break
		}
	}
	prefix := strings.Join(segments[:literal], separator)
	if prefix == "" || strings.HasSuffix(prefix, ":") {
		prefix += separator
	}
	return filepath.Join(append([]string{canonical(prefix)}, segments[literal:]...)...)
}

// Verdict is the runner's policy decision for one call.
type Verdict struct {
	Run      bool
	Timeout  time.Duration
	FailMode FailMode
	// Reason says why the handler is skipped or why the fallback applied;
	// empty for a plain run.
	Reason string
	// Degraded marks a verdict the handler's fallback decided because the
	// policy or the payload cwd could not be used; when the verdict skips,
	// the runner reports the reason on stderr.
	Degraded bool
}

// Invocation is what the runner knows about one call when it decides.
type Invocation struct {
	Bundle  string
	Handler Handler
	Pair    Pair
	// Cwd is the payload's canonical cwd, or "" when it is missing or
	// ambiguous.
	Cwd string
	// Unattended reports an unattended run.
	Unattended bool
	// PayloadUnreadable reports a payload that could not be read whole, so
	// its cwd is unknown rather than missing.
	PayloadUnreadable bool
}

// Evaluate decides one call. An unreadable or invalid policy, and a
// repo-scoped policy with no usable cwd, apply the handler's declared
// fallback. With an unreadable payload only the skips that do not depend
// on it apply; repo scope cannot be judged, so the call runs on to the
// runner, which answers the read failure under failMode.
func Evaluate(policy Policy, policyErr error, call Invocation) Verdict {
	if policyErr != nil {
		return fallbackVerdict(call, "policy.yaml cannot be used: "+policyErr.Error())
	}
	effective := policy.Resolve(call.Bundle, call.Handler.ID, call.Pair)
	if err := effective.Check(call.Pair); err != nil {
		return fallbackVerdict(call, "policy.yaml does not fit this hook: "+err.Error())
	}
	verdict := Verdict{Run: true, Timeout: effective.Timeout, FailMode: effective.FailMode}
	switch {
	case !effective.Enabled:
		verdict.Run, verdict.Reason = false, "disabled"
	case call.Unattended && effective.Unattended == UnattendedSkip:
		verdict.Run, verdict.Reason = false, "unattended"
	case call.PayloadUnreadable:
	case effective.Repos.scoped() && call.Cwd == "":
		verdict.Run = call.Handler.Fallback == FallbackRun
		verdict.Reason = "no usable cwd for the repo scope; fallback " + string(call.Handler.Fallback)
		verdict.Degraded = true
	case effective.Repos.scoped() && !effective.Repos.Contains(call.Cwd):
		verdict.Run, verdict.Reason = false, "out of repo scope"
	}
	return verdict
}

// fallbackVerdict is the handler's declared mechanism-side fallback: skip,
// or run with the default timeout and fail-closed exactly where the host
// enforces.
func fallbackVerdict(call Invocation, reason string) Verdict {
	verdict := Verdict{Run: call.Handler.Fallback == FallbackRun, Timeout: call.Pair.DefaultTimeout(), FailMode: FailOpen, Reason: reason + "; fallback " + string(call.Handler.Fallback), Degraded: true}
	if call.Pair.Enforcing() {
		verdict.FailMode = FailClosed
	}
	return verdict
}

// Unattended reports whether environ marks an unattended run: a truthy
// ME_UNATTENDED or AGY_UNATTENDED, or any non-empty OWL_DISPATCH_RUN*.
// Truthy is any non-empty value other than 0, false, no, or off.
func Unattended(environ []string) bool {
	for _, entry := range environ {
		name, value, _ := strings.Cut(entry, "=")
		value = strings.TrimSpace(value)
		switch {
		case value == "":
		case strings.HasPrefix(name, "OWL_DISPATCH_RUN"):
			return true
		case name == "ME_UNATTENDED" || name == "AGY_UNATTENDED":
			switch strings.ToLower(value) {
			case "0", "false", "no", "off":
			default:
				return true
			}
		}
	}
	return false
}
