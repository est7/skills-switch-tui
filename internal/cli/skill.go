package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/loaful/agentrig/internal/guide"
	"github.com/spf13/cobra"
)

const skillBin = "rig"

type skillTopicItem struct {
	Topic   string `json:"topic"`
	Summary string `json:"summary"`
	Bytes   int    `json:"bytes"`
}

type skillListOutput struct {
	Items     []skillTopicItem `json:"items"`
	Total     int              `json:"total"`
	Truncated bool             `json:"truncated"`
}

type skillShowOutput struct {
	Topic    string   `json:"topic"`
	Summary  string   `json:"summary,omitempty"`
	Bytes    int      `json:"bytes,omitempty"`
	Topics   []string `json:"topics,omitempty"`
	Markdown string   `json:"markdown"`
}

func newSkillCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:   "skill",
		Short: "Read and install the embedded AgentRig operator skill",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			return runGroupDefault(command, options)
		},
	}
	command.AddCommand(newSkillListCommand(options))
	command.AddCommand(newSkillShowCommand(options))
	command.AddCommand(newSkillInstallCommand(options))
	return command
}

func newSkillListCommand(options *rootOptions) *cobra.Command {
	var emitText bool
	var lf listFlags
	command := &cobra.Command{
		Use:   "list",
		Short: "List embedded guide topics shipped inside the rig binary",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			if emitText {
				if err := validateTextFlagCombinations(command, options); err != nil {
					return err
				}
				if command.Flags().Changed("limit") || command.Flags().Changed("offset") {
					return usageError("--text cannot be combined with --limit or --offset")
				}
				return emitRawText(command, guide.Index(skillBin))
			}
			topics := guide.Topics()
			all := make([]skillTopicItem, 0, len(topics))
			for _, tp := range topics {
				all = append(all, skillTopicItem{
					Topic:   tp.Name,
					Summary: tp.Summary,
					Bytes:   tp.Size,
				})
			}
			items, total, truncated := paginate(all, lf.limit, lf.offset)
			out := skillListOutput{
				Items:     items,
				Total:     total,
				Truncated: truncated,
			}
			return emitSuccess(command, options, out, emitOptions{complete: !truncated, isList: true}, func(w io.Writer) error {
				_, err := io.WriteString(w, guide.Index(skillBin))
				return err
			})
		},
	}
	command.Flags().BoolVar(&emitText, "text", false, "emit raw markdown topic index")
	registerListFlags(command, &lf)
	return command
}

func newSkillShowCommand(options *rootOptions) *cobra.Command {
	var emitText bool
	command := &cobra.Command{
		Use:   "show [topic]",
		Short: "Print one embedded guide topic as markdown (or the topic index without a topic)",
		Args:  maxArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			if emitText {
				if err := validateTextFlagCombinations(command, options); err != nil {
					return err
				}
			}
			if len(args) == 0 {
				idx := guide.Index(skillBin)
				if emitText {
					return emitRawText(command, idx)
				}
				out := skillShowOutput{
					Topic:    "",
					Topics:   guide.Names(),
					Markdown: idx,
				}
				return emitSuccess(command, options, out, emitOptions{complete: true}, func(w io.Writer) error {
					_, err := io.WriteString(w, idx)
					return err
				})
			}
			tp, ok := guide.Find(args[0])
			if !ok {
				return notFoundError("unknown skill topic %q; available topics: %s", args[0], strings.Join(guide.Names(), ", ")).
					WithHint("run `rig skill list` to inspect embedded guide topics").
					WithNextAction("rig skill list")
			}
			if emitText {
				return emitRawText(command, tp.Markdown)
			}
			out := skillShowOutput{
				Topic:    tp.Name,
				Summary:  tp.Summary,
				Bytes:    tp.Size,
				Markdown: tp.Markdown,
			}
			return emitSuccess(command, options, out, emitOptions{complete: true}, func(w io.Writer) error {
				_, err := io.WriteString(w, tp.Markdown)
				return err
			})
		},
	}
	command.Flags().BoolVar(&emitText, "text", false, "emit raw markdown")
	return command
}

func newSkillInstallCommand(options *rootOptions) *cobra.Command {
	var rawDir string
	var dryRun bool
	command := &cobra.Command{
		Use:   "install",
		Short: "Install the thin rig SKILL.md stub to <dir>/rig/SKILL.md",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			dirSet := command.Flags().Changed("dir")
			trimmedDir := strings.TrimSpace(rawDir)
			if dirSet {
				if trimmedDir == "" {
					return usageError("--dir cannot be empty; omit it for the default directory")
				}
				if strings.HasPrefix(trimmedDir, "-") {
					return usageError("--dir value %q looks like a flag; pass an explicit directory path (use ./%s for a dash-prefixed directory)", trimmedDir, trimmedDir)
				}
			}

			home, homeErr := resolveUserHome()
			defaultResRoot := ""
			if homeErr == nil && home != "" {
				defaultResRoot = filepath.Join(home, ".agents", "resources")
			}
			activeResRoot := defaultResRoot
			if strings.TrimSpace(options.resourcesRoot) != "" || strings.TrimSpace(os.Getenv("RIG_RESOURCES")) != "" {
				if r, err := resolveResourcesRoot(options.resourcesRoot); err == nil {
					activeResRoot = r
				}
			}
			catalogLocalShared := ""
			if activeResRoot != "" {
				catalogLocalShared = guide.CatalogDir(activeResRoot)
			}

			var targetDir string
			if !dirSet {
				if dir, isCat := guide.DefaultDir(home, activeResRoot); isCat {
					targetDir = dir
				} else if homeErr != nil || home == "" {
					return usageError("cannot resolve user home directory; pass --dir <path>")
				} else {
					targetDir = dir
				}
			} else {
				expanded := trimmedDir
				if trimmedDir == "~" || strings.HasPrefix(trimmedDir, "~/") || strings.HasPrefix(trimmedDir, "~"+string(filepath.Separator)) {
					if homeErr != nil || home == "" {
						return usageError("cannot expand ~ in --dir without a home directory")
					}
					if trimmedDir == "~" {
						expanded = home
					} else {
						expanded = filepath.Join(home, trimmedDir[2:])
					}
				}
				abs, err := filepath.Abs(expanded)
				if err != nil {
					return fmt.Errorf("resolve --dir %s: %w", trimmedDir, err)
				}
				targetDir = abs
			}

			res, err := guide.Install(guide.InstallOptions{
				Dir:                  targetDir,
				Bin:                  skillBin,
				DryRun:               dryRun,
				CatalogLocalShared:   catalogLocalShared,
				ResourcesRoot:        activeResRoot,
				DefaultResourcesRoot: defaultResRoot,
			})
			if err != nil {
				return err
			}
			return emitSuccess(command, options, res, emitOptions{complete: true}, func(w io.Writer) error {
				verb := "wrote"
				switch {
				case !res.Changed:
					verb = "unchanged"
				case res.DryRun:
					verb = "would write"
				}
				if _, err := fmt.Fprintf(w, "%s %s (was %s)\n", verb, res.Path, res.State); err != nil {
					return err
				}
				if res.NextAction != "" {
					_, err := fmt.Fprintf(w, "enable it with: %s\n", res.NextAction)
					return err
				}
				return nil
			})
		},
	}
	command.Flags().StringVar(&rawDir, "dir", "", "skills directory (default ~/.agents/resources/skills/local/shared when it exists, else ~/.agents/skills)")
	command.Flags().BoolVar(&dryRun, "dry-run", false, "preview what would be written without touching disk")
	return command
}

func validateTextFlagCombinations(_ *cobra.Command, options *rootOptions) error {
	if options == nil {
		return nil
	}
	if options.outputJSON {
		return usageError("--text and --json are mutually exclusive")
	}
	if len(options.fields) > 0 || strings.TrimSpace(options.rawFields) != "" {
		return usageError("--text cannot be combined with --fields")
	}
	return nil
}

func emitRawText(cmd *cobra.Command, text string) error {
	if cmd != nil {
		if _, sigErr, ok := signalExitFromContext(cmd.Context(), nil); ok {
			return sigErr
		}
	}
	return emitRaw(cmd, []byte(text), nil)
}
