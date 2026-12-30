package catalog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/filelock"
)

var tagNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Tag is a named domain skill group defined in catalog.yaml. Effective members
// are (all skills in Sources ∪ Skills) \ Exclude, resolved against the loaded
// catalog in deterministic skill ID order.
type Tag struct {
	Name        string
	Description string
	Sources     []string
	Skills      []string
	Exclude     []string
	Resolved    []Skill
}

type TagIssueKind string

const (
	TagIssueMissingSource  TagIssueKind = "missing-source"
	TagIssueMissingSkill   TagIssueKind = "missing-skill"
	TagIssueMissingExclude TagIssueKind = "missing-exclude"
)

type TagIssue struct {
	Tag    string
	Kind   TagIssueKind
	Target string
	Detail string
}

type TagAddRequest struct {
	Name           string
	Description    string
	SetDescription bool
	Sources        []string
	Skills         []string
	Exclude        []string
}

type TagRemoveRequest struct {
	Name    string
	All     bool
	Sources []string
	Skills  []string
	Exclude []string
}

// NormalizeTagName trims whitespace, lowercases, and validates a tag slug.
func NormalizeTagName(raw string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if !tagNamePattern.MatchString(normalized) {
		return "", fmt.Errorf("invalid tag name %q: must match %s", raw, tagNamePattern)
	}
	return normalized, nil
}

// Tag looks up a configured tag by name (case-insensitive).
func (c Catalog) Tag(name string) (Tag, bool) {
	normalized := strings.ToLower(strings.TrimSpace(name))
	tag, ok := c.tagsByName[normalized]
	return tag, ok
}

// TagNames returns every configured tag name in sorted order.
func (c Catalog) TagNames() []string {
	names := make([]string, 0, len(c.Tags))
	for _, tag := range c.Tags {
		names = append(names, tag.Name)
	}
	return names
}

// TagIssues inspects every configured tag for dangling references.
func (c Catalog) TagIssues() []TagIssue {
	issues := make([]TagIssue, 0)
	for _, tag := range c.Tags {
		for _, sourceID := range tag.Sources {
			if _, ok := c.Source(sourceID); !ok {
				issues = append(issues, TagIssue{
					Tag:    tag.Name,
					Kind:   TagIssueMissingSource,
					Target: sourceID,
					Detail: fmt.Sprintf("tag %q references unknown source %s", tag.Name, sourceID),
				})
			}
		}
		for _, skillID := range tag.Skills {
			if _, ok := c.Skill(skillID); !ok {
				issues = append(issues, TagIssue{
					Tag:    tag.Name,
					Kind:   TagIssueMissingSkill,
					Target: skillID,
					Detail: fmt.Sprintf("tag %q references unknown skill %s", tag.Name, skillID),
				})
			}
		}
		for _, skillID := range tag.Exclude {
			if _, ok := c.Skill(skillID); !ok {
				issues = append(issues, TagIssue{
					Tag:    tag.Name,
					Kind:   TagIssueMissingExclude,
					Target: skillID,
					Detail: fmt.Sprintf("tag %q excludes unknown skill %s", tag.Name, skillID),
				})
			}
		}
	}
	return issues
}

// resolveTags attaches resolved tag names to sources and skills (mutating both
// sources[i].Skills[j] and byID in place) and returns the sorted Tag list and
// lookup map.
func resolveTags(sources []Source, byID map[string]Skill, configured map[string]tagConfig) ([]Tag, map[string]Tag) {
	if len(configured) == 0 {
		return nil, map[string]Tag{}
	}
	sourceIndexByID := make(map[string]int, len(sources))
	for index, source := range sources {
		sourceIndexByID[source.ID] = index
	}
	tagNames := make([]string, 0, len(configured))
	for name := range configured {
		tagNames = append(tagNames, name)
	}
	sort.Strings(tagNames)

	sourceTags := make(map[string][]string)
	skillTags := make(map[string][]string)
	tagMemberIDs := make(map[string][]string, len(tagNames))
	normalizedConfigs := make(map[string]tagConfig, len(tagNames))

	for _, name := range tagNames {
		raw := configured[name]
		norm := tagConfig{
			Description: strings.TrimSpace(raw.Description),
			Sources:     sortedUniqueStrings(raw.Sources),
			Skills:      sortedUniqueStrings(raw.Skills),
			Exclude:     sortedUniqueStrings(raw.Exclude),
		}
		normalizedConfigs[name] = norm
		excludeSet := stringSet(norm.Exclude)
		members := make(map[string]bool)

		for _, sourceID := range norm.Sources {
			sourceIdx, ok := sourceIndexByID[sourceID]
			if !ok {
				continue
			}
			sourceTags[sourceID] = append(sourceTags[sourceID], name)
			for _, skill := range sources[sourceIdx].Skills {
				if !excludeSet[skill.ID] {
					members[skill.ID] = true
				}
			}
		}
		for _, skillID := range norm.Skills {
			if _, ok := byID[skillID]; !ok {
				continue
			}
			if !excludeSet[skillID] {
				members[skillID] = true
			}
		}

		ids := make([]string, 0, len(members))
		for skillID := range members {
			ids = append(ids, skillID)
			skillTags[skillID] = append(skillTags[skillID], name)
		}
		sort.Strings(ids)
		tagMemberIDs[name] = ids
	}

	for index := range sources {
		if tags := sourceTags[sources[index].ID]; len(tags) > 0 {
			sources[index].Tags = sortedUniqueStrings(tags)
		}
		for skillIdx := range sources[index].Skills {
			skillID := sources[index].Skills[skillIdx].ID
			if tags := skillTags[skillID]; len(tags) > 0 {
				sources[index].Skills[skillIdx].Tags = sortedUniqueStrings(tags)
				byID[skillID] = sources[index].Skills[skillIdx]
			}
		}
	}

	tags := make([]Tag, 0, len(tagNames))
	tagsByName := make(map[string]Tag, len(tagNames))
	for _, name := range tagNames {
		norm := normalizedConfigs[name]
		ids := tagMemberIDs[name]
		resolved := make([]Skill, 0, len(ids))
		for _, skillID := range ids {
			if skill, ok := byID[skillID]; ok {
				resolved = append(resolved, skill)
			}
		}
		tag := Tag{
			Name:        name,
			Description: norm.Description,
			Sources:     norm.Sources,
			Skills:      norm.Skills,
			Exclude:     norm.Exclude,
			Resolved:    resolved,
		}
		tags = append(tags, tag)
		tagsByName[name] = tag
	}
	return tags, tagsByName
}

// AddTag creates or updates a tag in catalog.yaml and returns the reloaded Tag.
func AddTag(root string, clients client.Registry, req TagAddRequest) (Tag, error) {
	name, err := NormalizeTagName(req.Name)
	if err != nil {
		return Tag{}, err
	}
	if !req.SetDescription && len(req.Sources) == 0 && len(req.Skills) == 0 && len(req.Exclude) == 0 {
		return Tag{}, errors.New("specify at least one --source, --skill, --exclude, or --description")
	}
	configPath := filepath.Join(root, "catalog.yaml")
	var result Tag
	err = filelock.WithExclusive(configPath, func() error {
		loaded, loadErr := Load(root, clients)
		if loadErr != nil {
			return loadErr
		}
		validatedSources := make([]string, 0, len(req.Sources))
		for _, sourceID := range req.Sources {
			src, ok := loaded.Source(sourceID)
			if !ok {
				return fmt.Errorf("unknown source %q", sourceID)
			}
			if src.IsArchived() {
				return fmt.Errorf("archived source %s cannot be tagged", sourceID)
			}
			validatedSources = append(validatedSources, sourceID)
		}
		validatedSkills := make([]Skill, 0, len(req.Skills))
		for _, skillID := range req.Skills {
			skill, ok := loaded.Skill(skillID)
			if !ok {
				return fmt.Errorf("unknown skill %q", skillID)
			}
			if src, ok := loaded.Source(skill.SourceID); ok && src.IsArchived() {
				return fmt.Errorf("archived skill %s cannot be tagged", skillID)
			}
			validatedSkills = append(validatedSkills, skill)
		}
		validatedExclude := make([]Skill, 0, len(req.Exclude))
		for _, skillID := range req.Exclude {
			skill, ok := loaded.Skill(skillID)
			if !ok {
				return fmt.Errorf("unknown skill %q", skillID)
			}
			validatedExclude = append(validatedExclude, skill)
		}

		if mutErr := mutateConfigLocked(root, func(config *configFile) error {
			if config.Tags == nil {
				config.Tags = make(map[string]tagConfig)
			}
			entry := config.Tags[name]
			if req.SetDescription {
				entry.Description = strings.TrimSpace(req.Description)
			}
			entry.Sources = sortedUniqueStrings(append(entry.Sources, validatedSources...))
			sourceSet := stringSet(entry.Sources)

			for _, skill := range validatedExclude {
				if !sourceSet[skill.SourceID] {
					return fmt.Errorf("cannot exclude skill %q: source %q is not in tag %q", skill.ID, skill.SourceID, name)
				}
			}

			// Apply excludes first, then direct skill adds so explicit skill adds
			// override previous excludes.
			excludeSet := stringSet(entry.Exclude)
			skillSet := stringSet(entry.Skills)
			for _, skill := range validatedExclude {
				excludeSet[skill.ID] = true
				delete(skillSet, skill.ID)
			}
			for _, skill := range validatedSkills {
				delete(excludeSet, skill.ID)
				if !sourceSet[skill.SourceID] {
					skillSet[skill.ID] = true
				}
			}
			// Drop redundant direct skills that are already covered by an attached source.
			for skillID := range skillSet {
				if skill, ok := loaded.Skill(skillID); ok && sourceSet[skill.SourceID] {
					delete(skillSet, skillID)
				}
			}
			entry.Skills = sortedKeys(skillSet)
			entry.Exclude = sortedKeys(excludeSet)
			if isEmptyTagConfig(entry) {
				return fmt.Errorf("tag %q cannot be empty: specify at least one --source, --skill, or non-empty --description", name)
			}
			config.Tags[name] = entry
			return nil
		}); mutErr != nil {
			return mutErr
		}

		reloaded, reloadErr := Load(root, clients)
		if reloadErr != nil {
			return reloadErr
		}
		result, _ = reloaded.Tag(name)
		return nil
	})
	return result, err
}

// RemoveTag removes members from an existing tag, or removes the entire tag
// when req.All is true. It returns whether the tag still exists and its updated
// state when present.
func RemoveTag(root string, clients client.Registry, req TagRemoveRequest) (Tag, bool, error) {
	name, err := NormalizeTagName(req.Name)
	if err != nil {
		return Tag{}, false, err
	}
	if !req.All && len(req.Sources) == 0 && len(req.Skills) == 0 && len(req.Exclude) == 0 {
		return Tag{}, false, errors.New("specify --all or at least one --source, --skill, or --exclude")
	}
	configPath := filepath.Join(root, "catalog.yaml")
	var result Tag
	var exists bool
	err = filelock.WithExclusive(configPath, func() error {
		var loaded *Catalog
		loadCatalog := func() (Catalog, error) {
			if loaded != nil {
				return *loaded, nil
			}
			c, loadErr := Load(root, clients)
			if loadErr != nil {
				return Catalog{}, loadErr
			}
			loaded = &c
			return c, nil
		}
		if mutErr := mutateConfigLocked(root, func(config *configFile) error {
			entry, ok := config.Tags[name]
			if !ok {
				return fmt.Errorf("unknown tag %q", name)
			}
			if req.All {
				delete(config.Tags, name)
				return nil
			}
			sourceSet := stringSet(entry.Sources)
			skillSet := stringSet(entry.Skills)
			excludeSet := stringSet(entry.Exclude)

			for _, sourceID := range req.Sources {
				if !sourceSet[sourceID] {
					return fmt.Errorf("source %q is not in tag %q", sourceID, name)
				}
				delete(sourceSet, sourceID)
				prefix := sourceID + "/"
				for excludedID := range excludeSet {
					if strings.HasPrefix(excludedID, prefix) {
						delete(excludeSet, excludedID)
					}
				}
			}
			for _, skillID := range req.Skills {
				if skillSet[skillID] {
					delete(skillSet, skillID)
					continue
				}
				c, loadErr := loadCatalog()
				if loadErr != nil {
					return loadErr
				}
				if skill, ok := c.Skill(skillID); ok && sourceSet[skill.SourceID] && !excludeSet[skillID] {
					excludeSet[skillID] = true
					continue
				}
				return fmt.Errorf("skill %q is not in tag %q", skillID, name)
			}
			for _, skillID := range req.Exclude {
				if !excludeSet[skillID] {
					return fmt.Errorf("skill %q is not excluded from tag %q", skillID, name)
				}
				delete(excludeSet, skillID)
			}

			entry.Sources = sortedKeys(sourceSet)
			entry.Skills = sortedKeys(skillSet)
			entry.Exclude = sortedKeys(excludeSet)
			if isEmptyTagConfig(entry) {
				delete(config.Tags, name)
			} else {
				config.Tags[name] = entry
			}
			return nil
		}); mutErr != nil {
			return mutErr
		}
		reloaded, reloadErr := Load(root, clients)
		if reloadErr != nil {
			return reloadErr
		}
		result, exists = reloaded.Tag(name)
		return nil
	})
	return result, exists, err
}

// SetSourceTags atomically sets the exact list of tags attached to sourceID.
func SetSourceTags(root string, clients client.Registry, sourceID string, desiredTags []string) error {
	normalized, err := normalizeTagList(desiredTags)
	if err != nil {
		return err
	}
	configPath := filepath.Join(root, "catalog.yaml")
	return filelock.WithExclusive(configPath, func() error {
		loaded, loadErr := Load(root, clients)
		if loadErr != nil {
			return loadErr
		}
		src, ok := loaded.Source(sourceID)
		if !ok {
			return fmt.Errorf("unknown source %q", sourceID)
		}
		if src.IsArchived() {
			return fmt.Errorf("archived source %s cannot be tagged", sourceID)
		}
		desiredSet := stringSet(normalized)
		return mutateConfigLocked(root, func(config *configFile) error {
			if config.Tags == nil {
				config.Tags = make(map[string]tagConfig)
			}
			prefix := sourceID + "/"
			for name, entry := range config.Tags {
				sourceSet := stringSet(entry.Sources)
				skillSet := stringSet(entry.Skills)
				excludeSet := stringSet(entry.Exclude)
				if desiredSet[name] {
					sourceSet[sourceID] = true
					for skillID := range skillSet {
						if strings.HasPrefix(skillID, prefix) {
							delete(skillSet, skillID)
						}
					}
				} else if sourceSet[sourceID] {
					delete(sourceSet, sourceID)
					for excludedID := range excludeSet {
						if strings.HasPrefix(excludedID, prefix) {
							delete(excludeSet, excludedID)
						}
					}
				}
				entry.Sources = sortedKeys(sourceSet)
				entry.Skills = sortedKeys(skillSet)
				entry.Exclude = sortedKeys(excludeSet)
				if isEmptyTagConfig(entry) {
					delete(config.Tags, name)
				} else {
					config.Tags[name] = entry
				}
			}
			for _, name := range normalized {
				if _, exists := config.Tags[name]; !exists {
					config.Tags[name] = tagConfig{Sources: []string{sourceID}}
				}
			}
			return nil
		})
	})
}

// SetSkillTags atomically sets the exact effective tags for skillID. Removing a
// tag inherited from skill.SourceID records skillID in that tag's Exclude list;
// re-adding it removes it from Exclude.
func SetSkillTags(root string, clients client.Registry, skillID string, desiredTags []string) error {
	normalized, err := normalizeTagList(desiredTags)
	if err != nil {
		return err
	}
	configPath := filepath.Join(root, "catalog.yaml")
	return filelock.WithExclusive(configPath, func() error {
		loaded, loadErr := Load(root, clients)
		if loadErr != nil {
			return loadErr
		}
		skill, ok := loaded.Skill(skillID)
		if !ok {
			return fmt.Errorf("unknown skill %q", skillID)
		}
		if src, ok := loaded.Source(skill.SourceID); ok && src.IsArchived() {
			return fmt.Errorf("archived skill %s cannot be tagged", skillID)
		}
		desiredSet := stringSet(normalized)
		return mutateConfigLocked(root, func(config *configFile) error {
			if config.Tags == nil {
				config.Tags = make(map[string]tagConfig)
			}
			for name, entry := range config.Tags {
				sourceSet := stringSet(entry.Sources)
				skillSet := stringSet(entry.Skills)
				excludeSet := stringSet(entry.Exclude)
				inherited := sourceSet[skill.SourceID]
				if desiredSet[name] {
					delete(excludeSet, skill.ID)
					if !inherited {
						skillSet[skill.ID] = true
					}
				} else {
					delete(skillSet, skill.ID)
					if inherited {
						excludeSet[skill.ID] = true
					}
				}
				entry.Skills = sortedKeys(skillSet)
				entry.Exclude = sortedKeys(excludeSet)
				if isEmptyTagConfig(entry) {
					delete(config.Tags, name)
				} else {
					config.Tags[name] = entry
				}
			}
			for _, name := range normalized {
				if _, exists := config.Tags[name]; !exists {
					config.Tags[name] = tagConfig{Skills: []string{skill.ID}}
				}
			}
			return nil
		})
	})
}

func pruneTagsInConfig(tags map[string]tagConfig, sourceIDs, skillIDs []string) bool {
	if len(tags) == 0 || (len(sourceIDs) == 0 && len(skillIDs) == 0) {
		return false
	}
	changed := false
	sourceSet := stringSet(sourceIDs)
	skillSet := stringSet(skillIDs)
	for name, entry := range tags {
		var nextSources []string
		for _, src := range entry.Sources {
			if sourceSet[src] {
				changed = true
				continue
			}
			nextSources = append(nextSources, src)
		}
		nextSkills := filterPrunedSkillIDs(entry.Skills, sourceSet, skillSet, &changed)
		nextExclude := filterPrunedSkillIDs(entry.Exclude, sourceSet, skillSet, &changed)
		entry.Sources = nextSources
		entry.Skills = nextSkills
		entry.Exclude = nextExclude
		if isEmptyTagConfig(entry) {
			delete(tags, name)
			changed = true
		} else {
			tags[name] = entry
		}
	}
	return changed
}

var errNoTagChange = errors.New("no tag change")

func pruneTagReferences(root string, sourceIDs, skillIDs []string) error {
	if len(sourceIDs) == 0 && len(skillIDs) == 0 {
		return nil
	}
	configPath := filepath.Join(root, "catalog.yaml")
	err := filelock.WithExclusive(configPath, func() error {
		if _, statErr := os.Stat(configPath); errors.Is(statErr, os.ErrNotExist) {
			return nil
		} else if statErr != nil {
			return fmt.Errorf("stat catalog config: %w", statErr)
		}
		return mutateConfigLocked(root, func(cfg *configFile) error {
			if !pruneTagsInConfig(cfg.Tags, sourceIDs, skillIDs) {
				return errNoTagChange
			}
			return nil
		})
	})
	if errors.Is(err, errNoTagChange) {
		return nil
	}
	return err
}

// CleanupTagReferences removes deleted source and skill references from
// catalog.yaml without rewriting the file when no tag referenced them.
func CleanupTagReferences(root string, sourceIDs, skillIDs []string) error {
	return pruneTagReferences(root, sourceIDs, skillIDs)
}

func filterPrunedSkillIDs(values []string, sourceSet, skillSet map[string]bool, changed *bool) []string {
	if len(values) == 0 {
		return nil
	}
	next := make([]string, 0, len(values))
	for _, skillID := range values {
		if skillSet[skillID] || matchingPrefixSource(sourceSet, skillID) != "" {
			*changed = true
			continue
		}
		next = append(next, skillID)
	}
	return next
}

func renameSourceTags(tags map[string]tagConfig, oldID, newID string) {
	if len(tags) == 0 {
		return
	}
	oldPrefix := oldID + "/"
	newPrefix := newID + "/"
	for name, entry := range tags {
		for index, src := range entry.Sources {
			if src == oldID {
				entry.Sources[index] = newID
			}
		}
		for index, skillID := range entry.Skills {
			if suffix, ok := strings.CutPrefix(skillID, oldPrefix); ok {
				entry.Skills[index] = newPrefix + suffix
			}
		}
		for index, skillID := range entry.Exclude {
			if suffix, ok := strings.CutPrefix(skillID, oldPrefix); ok {
				entry.Exclude[index] = newPrefix + suffix
			}
		}
		entry.Sources = sortedUniqueStrings(entry.Sources)
		entry.Skills = sortedUniqueStrings(entry.Skills)
		entry.Exclude = sortedUniqueStrings(entry.Exclude)
		tags[name] = entry
	}
}

func matchingPrefixSource(sources map[string]bool, skillID string) string {
	for sourceID := range sources {
		if strings.HasPrefix(skillID, sourceID+"/") {
			return sourceID
		}
	}
	return ""
}

func isEmptyTagConfig(entry tagConfig) bool {
	return strings.TrimSpace(entry.Description) == "" &&
		len(entry.Sources) == 0 &&
		len(entry.Skills) == 0 &&
		len(entry.Exclude) == 0
}

func normalizeTagList(values []string) ([]string, error) {
	result := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, raw := range values {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		name, err := NormalizeTagName(raw)
		if err != nil {
			return nil, err
		}
		if !seen[name] {
			seen[name] = true
			result = append(result, name)
		}
	}
	sort.Strings(result)
	return result, nil
}

func sortedUniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	cloned := append([]string(nil), values...)
	sort.Strings(cloned)
	return slices.Compact(cloned)
}

func stringSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[value] = true
	}
	return set
}

func sortedKeys(set map[string]bool) []string {
	if len(set) == 0 {
		return nil
	}
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
