package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/loaful/agentrig/internal/catalog"
	"github.com/loaful/agentrig/internal/i18n"
	"github.com/spf13/cobra"
)

func newSkillTagCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:     "tag",
		Aliases: []string{"tags"},
		Short:   "Organize skills into reusable domain tag groups",
		Args:    noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			return runGroupDefault(command, options)
		},
	}
	command.AddCommand(newSkillTagListCommand(options))
	command.AddCommand(newSkillTagShowCommand(options))
	command.AddCommand(newSkillTagAddCommand(options))
	command.AddCommand(newSkillTagRemoveCommand(options))
	return command
}

type tagListItem struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	SkillCount  int      `json:"skillCount"`
	Sources     []string `json:"sources,omitempty"`
	Skills      []string `json:"skills,omitempty"`
	Exclude     []string `json:"exclude,omitempty"`
	Resolved    []string `json:"resolved"`
}

type tagListOutput struct {
	Items     []tagListItem `json:"items"`
	Total     int           `json:"total"`
	Truncated bool          `json:"truncated"`
}

func toTagListItem(tag catalog.Tag) tagListItem {
	resolved := make([]string, 0, len(tag.Resolved))
	for _, skill := range tag.Resolved {
		resolved = append(resolved, skill.ID)
	}
	return tagListItem{
		Name:        tag.Name,
		Description: tag.Description,
		SkillCount:  len(tag.Resolved),
		Sources:     append([]string(nil), tag.Sources...),
		Skills:      append([]string(nil), tag.Skills...),
		Exclude:     append([]string(nil), tag.Exclude...),
		Resolved:    resolved,
	}
}

func newSkillTagListCommand(options *rootOptions) *cobra.Command {
	var lf listFlags
	command := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List configured skill tags and their member counts",
		Args:    noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			runtime, err := loadCatalogRuntime(options)
			if err != nil {
				return err
			}
			all := make([]tagListItem, 0, len(runtime.catalog.Tags))
			for _, tag := range runtime.catalog.Tags {
				item := toTagListItem(tag)
				item.Description = sanitizeListSnippet(item.Description, MaxListSnippetRunes)
				all = append(all, item)
			}
			items, total, truncated := paginate(all, lf.limit, lf.offset)
			out := tagListOutput{Items: items, Total: total, Truncated: truncated}
			return emitSuccess(command, options, out, emitOptions{complete: !truncated, isList: true}, func(w io.Writer) error {
				if len(items) == 0 {
					_, err := fmt.Fprintln(w, runtime.translator.Text(i18n.TagEmpty))
					return err
				}
				writer := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintf(writer, "%s\t%s\t%s\t%s\n",
					runtime.translator.Text(i18n.TagHeader),
					runtime.translator.Text(i18n.SkillsCountHeader),
					runtime.translator.Text(i18n.SourcesCountHeader),
					runtime.translator.Text(i18n.DescriptionHeader),
				)
				for _, item := range items {
					fmt.Fprintf(writer, "%s\t%d\t%d\t%s\n", item.Name, item.SkillCount, len(item.Sources), item.Description)
				}
				if err := writer.Flush(); err != nil {
					return err
				}
				if truncated {
					fmt.Fprintf(w, "showing %d of %d (pass --limit 0 for all)\n", len(items), total)
				}
				return nil
			})
		},
	}
	registerListFlags(command, &lf)
	return command
}

type tagShowSkill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Source      string `json:"source"`
	Description string `json:"description,omitempty"`
}

type tagShowOutput struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Sources     []string       `json:"sources,omitempty"`
	Skills      []string       `json:"skills,omitempty"`
	Exclude     []string       `json:"exclude,omitempty"`
	Resolved    []tagShowSkill `json:"resolved"`
}

func newSkillTagShowCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:   "show <tag>",
		Short: "Show one tag group and its resolved skills",
		Args:  exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			runtime, err := loadCatalogRuntime(options)
			if err != nil {
				return err
			}
			tag, ok := runtime.catalog.Tag(args[0])
			if !ok {
				return notFoundError("%s", runtime.translator.Text(i18n.UnknownTag, args[0])).
					WithNextAction("rig skills tag list")
			}
			resolved := make([]tagShowSkill, 0, len(tag.Resolved))
			for _, skill := range tag.Resolved {
				resolved = append(resolved, tagShowSkill{
					ID:          skill.ID,
					Name:        skill.Name,
					Source:      skill.SourceID,
					Description: skill.Description,
				})
			}
			output := tagShowOutput{
				Name:        tag.Name,
				Description: tag.Description,
				Sources:     append([]string(nil), tag.Sources...),
				Skills:      append([]string(nil), tag.Skills...),
				Exclude:     append([]string(nil), tag.Exclude...),
				Resolved:    resolved,
			}
			return emitSuccess(command, options, output, emitOptions{complete: true}, func(w io.Writer) error {
				fmt.Fprintf(w, "#%s\n", output.Name)
				if output.Description != "" {
					fmt.Fprintln(w, output.Description)
				}
				if len(output.Sources) > 0 {
					fmt.Fprintln(w, runtime.translator.Text(i18n.TagSourcesLabel, strings.Join(output.Sources, ", ")))
				}
				if len(output.Exclude) > 0 {
					fmt.Fprintln(w, runtime.translator.Text(i18n.TagExcludeLabel, strings.Join(output.Exclude, ", ")))
				}
				if len(output.Resolved) == 0 {
					fmt.Fprintln(w, runtime.translator.Text(i18n.TagNoResolvedSkills, output.Name))
					return nil
				}
				writer := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintf(writer, "%s\t%s\t%s\n",
					runtime.translator.Text(i18n.SkillHeader),
					runtime.translator.Text(i18n.NameHeader),
					runtime.translator.Text(i18n.DescriptionHeader),
				)
				for _, skill := range output.Resolved {
					fmt.Fprintf(writer, "%s\t%s\t%s\n", skill.ID, skill.Name, skill.Description)
				}
				return writer.Flush()
			})
		},
	}
	return command
}

func newSkillTagAddCommand(options *rootOptions) *cobra.Command {
	var sources, skills, exclude []string
	var description string
	command := &cobra.Command{
		Use:   "add <tag>",
		Short: "Create or add sources, skills, exclusions, or description to a tag",
		Args:  exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			runtime, err := loadSourceMutationRuntime(options)
			if err != nil {
				return err
			}
			tag, err := catalog.AddTag(runtime.resources.SkillsRoot(), runtime.catalog.Clients, catalog.TagAddRequest{
				Name:           args[0],
				Description:    description,
				SetDescription: command.Flags().Changed("description"),
				Sources:        sources,
				Skills:         skills,
				Exclude:        exclude,
			})
			if err != nil {
				return err
			}
			out := toTagListItem(tag)
			return emitSuccess(command, options, out, emitOptions{complete: true}, func(w io.Writer) error {
				_, err := fmt.Fprintln(w, runtime.translator.Text(i18n.TagUpdated, tag.Name, len(tag.Resolved)))
				return err
			})
		},
	}
	command.Flags().StringSliceVar(&sources, "source", nil, "source ID to include (repeatable)")
	command.Flags().StringSliceVar(&skills, "skill", nil, "skill ID to include (repeatable)")
	command.Flags().StringSliceVar(&exclude, "exclude", nil, "skill ID to exclude from source inheritance (repeatable)")
	command.Flags().StringVar(&description, "description", "", "tag description shown to humans and agents")
	return command
}

type tagRemoveOutput struct {
	Name    string       `json:"name"`
	Removed bool         `json:"removed"`
	Tag     *tagListItem `json:"tag,omitempty"`
}

func newSkillTagRemoveCommand(options *rootOptions) *cobra.Command {
	var sources, skills, exclude []string
	var removeAll bool
	command := &cobra.Command{
		Use:     "remove <tag>",
		Aliases: []string{"rm", "del", "delete"},
		Short:   "Remove sources, skills, exclusions, or an entire tag",
		Args:    exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			runtime, err := loadSourceMutationRuntime(options)
			if err != nil {
				return err
			}
			tag, exists, err := catalog.RemoveTag(runtime.resources.SkillsRoot(), runtime.catalog.Clients, catalog.TagRemoveRequest{
				Name:    args[0],
				All:     removeAll,
				Sources: sources,
				Skills:  skills,
				Exclude: exclude,
			})
			if err != nil {
				return err
			}
			normalized, _ := catalog.NormalizeTagName(args[0])
			out := tagRemoveOutput{Name: normalized, Removed: !exists}
			if exists {
				item := toTagListItem(tag)
				out.Tag = &item
			}
			return emitSuccess(command, options, out, emitOptions{complete: true}, func(w io.Writer) error {
				if !exists {
					_, err := fmt.Fprintln(w, runtime.translator.Text(i18n.TagRemoved, normalized))
					return err
				}
				_, err := fmt.Fprintln(w, runtime.translator.Text(i18n.TagUpdated, tag.Name, len(tag.Resolved)))
				return err
			})
		},
	}
	command.Flags().StringSliceVar(&sources, "source", nil, "source ID to remove (repeatable)")
	command.Flags().StringSliceVar(&skills, "skill", nil, "skill ID to remove (repeatable)")
	command.Flags().StringSliceVar(&exclude, "exclude", nil, "skill ID to remove from exclusions (repeatable)")
	command.Flags().BoolVar(&removeAll, "all", false, "remove the entire tag")
	return command
}

func localizeSkillTagCommands(command *cobra.Command, translator i18n.Translator) {
	command.Short = translator.Text(i18n.SkillsTagCommandShort)
	for _, child := range command.Commands() {
		switch child.Name() {
		case "list":
			child.Short = translator.Text(i18n.SkillsTagListShort)
			localizeOutputFlags(child, translator)
		case "show":
			child.Short = translator.Text(i18n.SkillsTagShowShort)
			localizeOutputFlags(child, translator)
		case "add":
			child.Short = translator.Text(i18n.SkillsTagAddShort)
			localizeOutputFlags(child, translator)
			if flag := child.Flags().Lookup("source"); flag != nil {
				flag.Usage = translator.Text(i18n.TagSourceFlag)
			}
			if flag := child.Flags().Lookup("skill"); flag != nil {
				flag.Usage = translator.Text(i18n.TagSkillFlag)
			}
			if flag := child.Flags().Lookup("exclude"); flag != nil {
				flag.Usage = translator.Text(i18n.TagExcludeFlag)
			}
			if flag := child.Flags().Lookup("description"); flag != nil {
				flag.Usage = translator.Text(i18n.TagDescriptionFlag)
			}
		case "remove":
			child.Short = translator.Text(i18n.SkillsTagRemoveShort)
			localizeOutputFlags(child, translator)
			if flag := child.Flags().Lookup("source"); flag != nil {
				flag.Usage = translator.Text(i18n.TagRemoveSourceFlag)
			}
			if flag := child.Flags().Lookup("skill"); flag != nil {
				flag.Usage = translator.Text(i18n.TagRemoveSkillFlag)
			}
			if flag := child.Flags().Lookup("exclude"); flag != nil {
				flag.Usage = translator.Text(i18n.TagRemoveExcludeFlag)
			}
			if flag := child.Flags().Lookup("all"); flag != nil {
				flag.Usage = translator.Text(i18n.TagRemoveAllFlag)
			}
		}
	}
}
