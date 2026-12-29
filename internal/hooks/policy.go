package hooks

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
	"github.com/est7/skills-switch-tui/internal/filelock"
	"gopkg.in/yaml.v3"
)

// policy.yaml is the runtime policy `hooks run` reads on every call (spec
// §3.3). Editing it never rewrites client config, so Codex hook trust
// survives every policy change. Top-level rules apply to every handler;
// `overrides` keyed `<bundle>` or `<bundle>/<handler>` refine them, the
// handler key over the bundle key over the top level, field by field.
//
//	enabled: true            # default true
//	repos:                   # absolute path globs matched against the
//	  include: [/src/*]      # payload cwd and its ancestors; exclude wins
//	  exclude: [/src/vendor]
//	timeout: 20s             # duration or integer seconds
//	failMode: open           # open | closed
//	overrides:
//	  guard/pre-bash: {failMode: closed}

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
	Overrides map[string]Rules `yaml:"overrides,omitempty"`
}

// Rules is one layer of policy; an unset field inherits.
type Rules struct {
	Enabled  *bool      `yaml:"enabled,omitempty"`
	Repos    *RepoScope `yaml:"repos,omitempty"`
	Timeout  *Timeout   `yaml:"timeout,omitempty"`
	FailMode FailMode   `yaml:"failMode,omitempty"`
}

// RepoScope limits a handler to the repositories whose payload cwd matches.
type RepoScope struct {
	Include []string `yaml:"include,omitempty"`
	Exclude []string `yaml:"exclude,omitempty"`
}

// Timeout is a policy timeout: a Go duration string or integer seconds.
type Timeout struct {
	time.Duration
}

// MarshalYAML encodes t as a Go duration string such as "20s", matching what
// UnmarshalYAML reads.
func (t Timeout) MarshalYAML() (any, error) {
	return t.String(), nil
}

// ParseTimeout parses a CLI or YAML policy timeout string: a positive Go
// duration such as "20s" or positive integer seconds such as "30".
func ParseTimeout(raw string) (Timeout, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Timeout{}, errors.New("timeout must be a positive duration such as 30s or integer seconds")
	}
	if seconds, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		if seconds <= 0 {
			return Timeout{}, fmt.Errorf("timeout must be positive, not %ds", seconds)
		}
		if seconds > math.MaxInt64/int64(time.Second) {
			return Timeout{}, fmt.Errorf("timeout %d s is out of range", seconds)
		}
		return Timeout{Duration: time.Duration(seconds) * time.Second}, nil
	}
	duration, err := time.ParseDuration(trimmed)
	if err != nil {
		return Timeout{}, fmt.Errorf("timeout %q must be a duration such as 30s or integer seconds", raw)
	}
	if duration <= 0 {
		return Timeout{}, fmt.Errorf("timeout must be positive, not %s", duration)
	}
	return Timeout{Duration: duration}, nil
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

// LoadPolicy reads policy.yaml confined inside <resourcesRoot>/hooks/.bundles.
// A missing file is the default policy; a symlink or non-regular file at the
// policy path (or a symlinked hooks/.bundles ancestor) is rejected.
func LoadPolicy(resourcesRoot string) (Policy, error) {
	slot, err := resolveConfinedPolicySlot(resourcesRoot)
	if err != nil {
		return Policy{}, err
	}
	return loadPolicyFromSlot(slot)
}

func loadPolicyFromSlot(slot confinedPolicySlot) (Policy, error) {
	if !slot.exists {
		return Policy{}, nil
	}
	data, err := os.ReadFile(slot.policyPath)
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
	if err := checkPolicyKeys(data); err != nil {
		return Policy{}, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var policy Policy
	if err := decoder.Decode(&policy); err != nil && !errors.Is(err, io.EOF) {
		if unknown := decoderUnknownFieldError(err); unknown != nil {
			return Policy{}, unknown
		}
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

// policySchemaKeys lists the YAML keys the policy struct type t accepts,
// following inline embedded structs, so the strict schema has one source.
func policySchemaKeys(t reflect.Type) []string {
	var keys []string
	for index := 0; index < t.NumField(); index++ {
		field := t.Field(index)
		name, options, _ := strings.Cut(field.Tag.Get("yaml"), ",")
		if strings.Contains(options, "inline") {
			keys = append(keys, policySchemaKeys(field.Type)...)
			continue
		}
		if name != "" && name != "-" {
			keys = append(keys, name)
		}
	}
	return keys
}

// unknownPolicyFieldError names a policy.yaml key outside the schema with
// the keys there are, so an old file fails loudly with a way to fix it.
type unknownPolicyFieldError struct {
	field   string
	allowed []string
}

func (e *unknownPolicyFieldError) Error() string {
	if len(e.allowed) == 0 {
		return fmt.Sprintf("%s: unknown field %q; delete the field or fix its name", PolicyFile, e.field)
	}
	return fmt.Sprintf("%s: unknown field %q; supported fields are %s; delete the field or fix its name",
		PolicyFile, e.field, strings.Join(e.allowed, ", "))
}

// decoderUnknownFieldError turns the strict decoder's unknown-field
// diagnostics into actionable errors naming the field and the keys that
// exist. The schema pre-scan resolves the effective mapping itself and can
// miss a key the decoder reaches through YAML merge's own key rules, so the
// decoder's diagnostic is the backstop that keeps such a file from falling
// back to a handler.
func decoderUnknownFieldError(err error) error {
	var typeErr *yaml.TypeError
	if !errors.As(err, &typeErr) {
		return nil
	}
	var problems []error
	var other []string
	for _, message := range typeErr.Errors {
		field, typeName, ok := decoderUnknownField(message)
		if !ok {
			other = append(other, message)
			continue
		}
		problems = append(problems, &unknownPolicyFieldError{field: field, allowed: unknownFieldAllowed(typeName)})
	}
	if len(problems) == 0 {
		return nil
	}
	if len(other) > 0 {
		problems = append(problems, fmt.Errorf("decode %s: %s", PolicyFile, strings.Join(other, "; ")))
	}
	return errors.Join(problems...)
}

// decoderUnknownField reads one strict decoder diagnostic of the form
// "line N: field <name> not found in type <type>". A diagnostic must start
// with that form (after its line prefix), so a phrase embedded in another
// error, such as a duplicate mapping key, is not misread as an unknown field.
func decoderUnknownField(message string) (field, typeName string, ok bool) {
	rest := message
	if strings.HasPrefix(rest, "line ") {
		colon := strings.Index(rest, ": ")
		if colon < 0 {
			return "", "", false
		}
		rest = rest[colon+2:]
	}
	const fieldPrefix = "field "
	const typeMarker = " not found in type "
	if !strings.HasPrefix(rest, fieldPrefix) {
		return "", "", false
	}
	rest = rest[len(fieldPrefix):]
	middle := strings.LastIndex(rest, typeMarker)
	if middle < 0 {
		return "", "", false
	}
	field = rest[:middle]
	typeName = rest[middle+len(typeMarker):]
	if field == "" || typeName == "" {
		return "", "", false
	}
	return field, typeName, true
}

func unknownFieldAllowed(typeName string) []string {
	switch {
	case strings.HasSuffix(typeName, ".Policy"):
		return policySchemaKeys(reflect.TypeOf(Policy{}))
	case strings.HasSuffix(typeName, ".Rules"):
		return policySchemaKeys(reflect.TypeOf(Rules{}))
	case strings.HasSuffix(typeName, ".RepoScope"):
		return policySchemaKeys(reflect.TypeOf(RepoScope{}))
	default:
		return nil
	}
}

// policyMappingEntry is one key of a YAML mapping node with its value.
type policyMappingEntry struct {
	key   string
	value *yaml.Node
}

// policyKeyWalker lists the effective YAML entries of mapping nodes: aliases
// resolved, `<<` merge keys expanded in their declared precedence (the
// mapping's own keys win, then earlier merge sources over later ones), keyed
// by the scalar text the typed decoder reads, so numeric scalar keys match
// the decoder. Effective entries are memoized per node, so a merge DAG is
// expanded once. A cyclic alias graph is left to the decoder: a reference
// back into the mapping being walked contributes no entries.
type policyKeyWalker struct {
	path  map[*yaml.Node]bool
	cache map[*yaml.Node][]policyMappingEntry
}

func newPolicyKeyWalker() *policyKeyWalker {
	return &policyKeyWalker{path: map[*yaml.Node]bool{}, cache: map[*yaml.Node][]policyMappingEntry{}}
}

func (w *policyKeyWalker) mappingEntries(node *yaml.Node) []policyMappingEntry {
	node = resolveAlias(node)
	if node == nil || node.Kind != yaml.MappingNode || w.path[node] {
		return nil
	}
	if entries, ok := w.cache[node]; ok {
		return entries
	}
	w.path[node] = true
	defer delete(w.path, node)
	var entries []policyMappingEntry
	seen := map[string]bool{}
	add := func(entry policyMappingEntry) {
		if seen[entry.key] {
			return
		}
		seen[entry.key] = true
		entries = append(entries, entry)
	}
	var merges []*yaml.Node
	for index := 0; index+1 < len(node.Content); index += 2 {
		key, value := resolveAlias(node.Content[index]), node.Content[index+1]
		if key == nil {
			continue
		}
		if key.Tag == "!!merge" {
			merged := resolveAlias(value)
			if merged == nil {
				continue
			}
			if merged.Kind == yaml.SequenceNode {
				merges = append(merges, merged.Content...)
			} else {
				merges = append(merges, merged)
			}
			continue
		}
		if key.Kind != yaml.ScalarNode {
			continue // the decoder reports a key that is not a scalar
		}
		add(policyMappingEntry{key: key.Value, value: value})
	}
	for _, source := range merges {
		for _, entry := range w.mappingEntries(source) {
			add(entry)
		}
	}
	w.cache[node] = entries
	return entries
}

func (w *policyKeyWalker) checkRepoScopeKeys(node *yaml.Node, prefix string, allowed []string, unknown func(string, []string)) {
	for _, field := range w.mappingEntries(node) {
		if !slices.Contains(allowed, field.key) {
			unknown(prefix+field.key, allowed)
		}
	}
}

func resolveAlias(node *yaml.Node) *yaml.Node {
	if node == nil || node.Kind != yaml.AliasNode {
		return node
	}
	seen := map[*yaml.Node]bool{}
	for node != nil && node.Kind == yaml.AliasNode {
		if seen[node] {
			return nil
		}
		seen[node] = true
		node = node.Alias
	}
	return node
}

// checkPolicyKeys rejects every effective policy.yaml key outside the strict
// schema, including nested repo-scope keys and keys brought in by YAML
// merges, aliases, and numeric scalar keys, so a file written for a field
// this version does not have fails loudly with the field's name and the keys
// that exist instead of a generic decoder error. A malformed alias graph is
// left to ParsePolicy's decoder.
func checkPolicyKeys(data []byte) error {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil || len(document.Content) == 0 {
		return nil // ParsePolicy's decoder reports malformed YAML
	}
	root := resolveAlias(document.Content[0])
	if root == nil || root.Kind != yaml.MappingNode {
		return nil // ParsePolicy's decoder reports a non-mapping policy
	}
	allowedPolicy := policySchemaKeys(reflect.TypeOf(Policy{}))
	allowedOverride := policySchemaKeys(reflect.TypeOf(Rules{}))
	allowedRepos := policySchemaKeys(reflect.TypeOf(RepoScope{}))
	walker := newPolicyKeyWalker()
	var problems []error
	seen := map[string]bool{}
	unknown := func(field string, allowed []string) {
		if seen[field] {
			return
		}
		seen[field] = true
		problems = append(problems, &unknownPolicyFieldError{field: field, allowed: allowed})
	}
	for _, top := range walker.mappingEntries(root) {
		if !slices.Contains(allowedPolicy, top.key) {
			unknown(top.key, allowedPolicy)
			continue
		}
		switch top.key {
		case "repos":
			walker.checkRepoScopeKeys(top.value, "repos.", allowedRepos, unknown)
		case "overrides":
			for _, scope := range walker.mappingEntries(top.value) {
				for _, field := range walker.mappingEntries(scope.value) {
					if !slices.Contains(allowedOverride, field.key) {
						unknown("overrides."+scope.key+"."+field.key, allowedOverride)
						continue
					}
					if field.key == "repos" {
						walker.checkRepoScopeKeys(field.value, "overrides."+scope.key+".repos.", allowedRepos, unknown)
					}
				}
			}
		}
	}
	return errors.Join(problems...)
}

func (r Rules) check(prefix string) error {
	var problems []error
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

// ParsePolicyScope parses an override scope key: `<bundle>` or
// `<bundle>/<handler>`.
func ParsePolicyScope(scope string) (string, string, error) {
	return parseOverrideKey(scope)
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
	Enabled  bool
	Repos    RepoScope
	Timeout  time.Duration
	FailMode FailMode
}

// Resolve layers the defaults, the top-level rules, the bundle override,
// and the handler override. failMode defaults to open, except on a pair
// with no native abstention, where it defaults to closed.
func (p Policy) Resolve(bundle, handler string, pair Pair) Effective {
	effective := Effective{Enabled: true, Timeout: pair.DefaultTimeout(), FailMode: FailOpen}
	if !pair.Abstains() {
		effective.FailMode = FailClosed
	}
	for _, layer := range []Rules{p.Rules, p.Overrides[bundle], p.Overrides[bundle+"/"+handler]} {
		if layer.Enabled != nil {
			effective.Enabled = *layer.Enabled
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

// ValidatePolicy is the plan-time check: policy syntax is valid, every
// override names a handler of bundles, and the effective policy fits every
// pair each handler binds.
func ValidatePolicy(policy Policy, bundles []Bundle) error {
	byID := make(map[string]Bundle, len(bundles))
	for _, bundle := range bundles {
		byID[bundle.ID] = bundle
	}
	problems := []error{policy.check("")}
	for _, key := range sortedKeys(policy.Overrides) {
		bundleID, handlerID, err := parseOverrideKey(key)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		problems = append(problems, policy.Overrides[key].check("overrides."+key+"."))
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

// ResolvedBinding is the runtime effective policy for one (bundle, handler,
// binding): either the declared effective policy when it passes
// Effective.Check(pair), or the handler's mechanism-side fallback when the
// declared policy does not fit the pair (matching Evaluate and Audit).
type ResolvedBinding struct {
	Effective Effective
	Fallback  Fallback
	Invalid   error
}

// ResolveForBinding resolves p for handler on binding and checks it against
// binding.Pair(). When the declared policy does not fit the pair, Invalid
// names why and Effective holds the fallback values Evaluate applies at
// runtime.
func (p Policy) ResolveForBinding(bundle string, handler Handler, binding Binding) ResolvedBinding {
	pair := binding.Pair()
	effective := p.Resolve(bundle, binding.Handler, pair)
	if err := effective.Check(pair); err != nil {
		verdict := fallbackVerdict(Invocation{Bundle: bundle, Handler: handler, Pair: pair}, "")
		return ResolvedBinding{
			Effective: Effective{
				Enabled:  verdict.Run,
				Timeout:  verdict.Timeout,
				FailMode: verdict.FailMode,
			},
			Fallback: handler.Fallback,
			Invalid:  err,
		}
	}
	return ResolvedBinding{Effective: effective}
}

const (
	newPolicyFileMode = 0o644
	policyLockName    = ".policy.lock"
)

// confinedPolicySlot pins one canonical resources root and its confined
// hooks/.bundles/policy.yaml and lock paths so a symlinked resourcesRoot alias
// cannot retarget a locked read-modify-write into another catalog.
type confinedPolicySlot struct {
	canonicalRoot string
	bundlesDir    string
	policyPath    string
	lockPath      string
	exists        bool
}

// resolveConfinedPolicySlot canonicalizes resourcesRoot, verifies that hooks
// and .bundles under it are real directories (never symlinks escaping the
// catalog), and pins <canonicalBundlesDir>/policy.yaml as a non-symlink
// regular file slot.
func resolveConfinedPolicySlot(resourcesRoot string) (confinedPolicySlot, error) {
	canonicalRoot, err := resolveCanonicalPath(resourcesRoot)
	if err != nil {
		return confinedPolicySlot{}, fmt.Errorf("resolve resources root %s: %w", resourcesRoot, err)
	}
	if info, statErr := os.Stat(canonicalRoot); statErr == nil && !info.IsDir() {
		return confinedPolicySlot{}, fmt.Errorf("resources root %s exists and is not a directory", canonicalRoot)
	} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return confinedPolicySlot{}, fmt.Errorf("inspect resources root %s: %w", canonicalRoot, statErr)
	}
	current := canonicalRoot
	ancestorsExist := true
	for _, segment := range []string{"hooks", ".bundles"} {
		current = filepath.Join(current, segment)
		if !ancestorsExist {
			continue
		}
		info, lstatErr := os.Lstat(current)
		if errors.Is(lstatErr, os.ErrNotExist) {
			ancestorsExist = false
			continue
		}
		if lstatErr != nil {
			return confinedPolicySlot{}, fmt.Errorf("inspect %s: %w", current, lstatErr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return confinedPolicySlot{}, fmt.Errorf("hook bundles path %s must be a real directory, not a symlink", current)
		}
		if !info.IsDir() {
			return confinedPolicySlot{}, fmt.Errorf("hook bundles path %s exists and is not a directory", current)
		}
	}
	slot := confinedPolicySlot{
		canonicalRoot: canonicalRoot,
		bundlesDir:    current,
		policyPath:    filepath.Join(current, PolicyFile),
		lockPath:      filepath.Join(current, policyLockName),
	}
	if !ancestorsExist {
		return slot, nil
	}
	info, lstatErr := os.Lstat(slot.policyPath)
	if errors.Is(lstatErr, os.ErrNotExist) {
		return slot, nil
	}
	if lstatErr != nil {
		return confinedPolicySlot{}, fmt.Errorf("inspect policy file %s: %w", slot.policyPath, lstatErr)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return confinedPolicySlot{}, fmt.Errorf("policy file %s must be a regular file, not a symlink", slot.policyPath)
	}
	if !info.Mode().IsRegular() {
		return confinedPolicySlot{}, fmt.Errorf("policy file %s must be a regular file", slot.policyPath)
	}
	slot.exists = true
	return slot, nil
}

func verifyConfinedPolicySlot(resourcesRoot string, pinned confinedPolicySlot) (confinedPolicySlot, error) {
	current, err := resolveConfinedPolicySlot(resourcesRoot)
	if err != nil {
		return confinedPolicySlot{}, err
	}
	if current.canonicalRoot != pinned.canonicalRoot || current.policyPath != pinned.policyPath {
		return confinedPolicySlot{}, fmt.Errorf("resources root %s changed during operation: it now leads to %s, not %s", resourcesRoot, current.canonicalRoot, pinned.canonicalRoot)
	}
	return current, nil
}

// SavePolicy validates policy against bundles at plan time and atomically
// writes ONLY the confined <resourcesRoot>/hooks/.bundles/policy.yaml under
// an exclusive file lock. It refuses symlinks, aborts if resourcesRoot
// retargets concurrently, and never touches client configs.
func SavePolicy(resourcesRoot string, policy Policy, bundles []Bundle) (bool, error) {
	normalized := normalizePolicy(policy)
	if err := ValidatePolicy(normalized, bundles); err != nil {
		return false, err
	}
	pinned, err := resolveConfinedPolicySlot(resourcesRoot)
	if err != nil {
		return false, err
	}
	var changed bool
	err = filelock.WithExclusive(pinned.lockPath, func() error {
		var writeErr error
		changed, writeErr = writePolicyLocked(resourcesRoot, pinned, normalized)
		return writeErr
	})
	return changed, err
}

// UpdatePolicy pins one canonical resources root and policy slot, locks it
// exclusively, reads policy and bundles from that exact pinned root, applies
// mutate, validates the result, and writes policy.yaml only when its canonical
// YAML bytes change and resourcesRoot still resolves to the pinned catalog.
func UpdatePolicy(resourcesRoot string, mutate func(*Policy) error) (Policy, bool, error) {
	pinned, err := resolveConfinedPolicySlot(resourcesRoot)
	if err != nil {
		return Policy{}, false, err
	}
	var updated Policy
	var changed bool
	err = filelock.WithExclusive(pinned.lockPath, func() error {
		current, err := verifyConfinedPolicySlot(resourcesRoot, pinned)
		if err != nil {
			return err
		}
		policy, err := loadPolicyFromSlot(current)
		if err != nil {
			return fmt.Errorf("%s: %w", current.policyPath, err)
		}
		if err := mutate(&policy); err != nil {
			return err
		}
		if _, err := verifyConfinedPolicySlot(resourcesRoot, pinned); err != nil {
			return err
		}
		normalized := normalizePolicy(policy)
		bundles, err := LoadBundles(pinned.canonicalRoot)
		if err != nil {
			return err
		}
		if err := ValidatePolicy(normalized, bundles); err != nil {
			return err
		}
		changed, err = writePolicyLocked(resourcesRoot, pinned, normalized)
		if err != nil {
			return err
		}
		updated = normalized
		return nil
	})
	return updated, changed, err
}

func writePolicyLocked(resourcesRoot string, pinned confinedPolicySlot, normalized Policy) (bool, error) {
	current, err := verifyConfinedPolicySlot(resourcesRoot, pinned)
	if err != nil {
		return false, err
	}
	var existing []byte
	var mode os.FileMode
	if current.exists {
		info, lstatErr := os.Lstat(pinned.policyPath)
		if lstatErr != nil {
			return false, fmt.Errorf("inspect policy file %s: %w", pinned.policyPath, lstatErr)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return false, fmt.Errorf("policy file %s must be a regular file, not a symlink", pinned.policyPath)
		}
		mode = info.Mode().Perm()
		existing, err = os.ReadFile(pinned.policyPath)
		if err != nil {
			return false, fmt.Errorf("read policy file %s: %w", pinned.policyPath, err)
		}
	}
	if !current.exists && isEmptyPolicy(normalized) {
		return false, nil
	}
	encoded, err := encodePolicy(normalized)
	if err != nil {
		return false, fmt.Errorf("encode policy file %s: %w", pinned.policyPath, err)
	}
	if current.exists && bytes.Equal(existing, encoded) {
		return false, nil
	}
	if !current.exists || mode == 0 {
		mode = newPolicyFileMode
	}
	created, err := atomicfile.EnsureParentDirectory(pinned.bundlesDir)
	if err != nil {
		return false, fmt.Errorf("prepare policy directory for %s: %w", pinned.policyPath, err)
	}
	// Re-verify confinement and alias pinning right before writing so a
	// concurrent symlink swap cannot redirect the write to another catalog.
	if _, verifyErr := verifyConfinedPolicySlot(resourcesRoot, pinned); verifyErr != nil {
		atomicfile.RemoveDirectories(created)
		return false, verifyErr
	}
	if err := atomicfile.Write(pinned.policyPath, encoded, mode); err != nil {
		atomicfile.RemoveDirectories(created)
		return false, fmt.Errorf("write policy file %s: %w", pinned.policyPath, err)
	}
	return true, nil
}

func normalizePolicy(policy Policy) Policy {
	normalized := Policy{
		Rules: normalizeRules(policy.Rules, true),
	}
	if len(policy.Overrides) > 0 {
		overrides := make(map[string]Rules, len(policy.Overrides))
		for key, rules := range policy.Overrides {
			clean := normalizeRules(rules, false)
			if !isEmptyRules(clean) {
				overrides[key] = clean
			}
		}
		if len(overrides) > 0 {
			normalized.Overrides = overrides
		}
	}
	return normalized
}

func normalizeRules(rules Rules, topLevel bool) Rules {
	clean := Rules{
		FailMode: rules.FailMode,
	}
	if rules.Enabled != nil {
		v := *rules.Enabled
		clean.Enabled = &v
	}
	if rules.Timeout != nil {
		t := *rules.Timeout
		clean.Timeout = &t
	}
	if rules.Repos != nil {
		var scope RepoScope
		if len(rules.Repos.Include) > 0 {
			scope.Include = append([]string(nil), rules.Repos.Include...)
		}
		if len(rules.Repos.Exclude) > 0 {
			scope.Exclude = append([]string(nil), rules.Repos.Exclude...)
		}
		if !topLevel || scope.scoped() {
			clean.Repos = &scope
		}
	}
	return clean
}

func isEmptyRules(rules Rules) bool {
	return rules.Enabled == nil &&
		rules.Repos == nil &&
		rules.Timeout == nil &&
		rules.FailMode == ""
}

func isEmptyPolicy(policy Policy) bool {
	return isEmptyRules(policy.Rules) && len(policy.Overrides) == 0
}

func encodePolicy(policy Policy) ([]byte, error) {
	if isEmptyPolicy(policy) {
		return []byte("{}\n"), nil
	}
	var buffer bytes.Buffer
	encoder := yaml.NewEncoder(&buffer)
	encoder.SetIndent(2)
	if err := encoder.Encode(policy); err != nil {
		_ = encoder.Close()
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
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
