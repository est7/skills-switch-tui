package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/loaful/agentrig/internal/i18n"
	"github.com/loaful/agentrig/internal/project"
	"github.com/loaful/agentrig/internal/resolve"
	"github.com/spf13/cobra"
)

func newResolveCommand(options *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "resolve <target>",
		Short: "Resolve a skill, resource ID, short name, or filesystem path to its authoritative source",
		Args:  exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			target := args[0]
			translator, err := i18n.FromEnvironment(options.language)
			if err != nil {
				return usageError("%s", err.Error())
			}
			resourcesRoot, err := resolveResourcesRoot(options.resourcesRoot)
			if err != nil {
				return err
			}
			userHome, err := resolveUserHome()
			if err != nil {
				return err
			}
			projectRoot, err := resolveResolveProject(options.projectRoot, translator)
			if err != nil {
				return err
			}
			workingDir, _ := os.Getwd()

			resolver, err := resolve.New(resolve.Config{
				ResourcesRoot: resourcesRoot,
				ProjectRoot:   projectRoot,
				UserHome:      userHome,
				WorkingDir:    workingDir,
			})
			if err != nil {
				return err
			}
			result, err := resolver.Resolve(target)
			if err != nil {
				if errors.Is(err, resolve.ErrNotFound) {
					return notFoundError("could not resolve %q in catalog or filesystem", target).
						WithHint("pass a catalog ID, short resource name, or existing projection/SSOT path").
						WithNextAction("rig skills list --scope global")
				}
				return err
			}
			return emitSuccess(command, options, result, emitOptions{complete: true}, func(w io.Writer) error {
				return renderResolveResult(w, result)
			})
		},
	}
}

// resolveResolveProject accepts any existing directory for --project (Git repo
// or not), returning exit 4 for a missing explicit path and exit 2 for a
// non-directory. When --project is omitted, it uses the nearest Git root if
// inside one, falling back to the current working directory.
func resolveResolveProject(configured string, translator i18n.Translator) (string, error) {
	if configured != "" {
		abs, err := filepath.Abs(configured)
		if err != nil {
			return "", fmt.Errorf("resolve project directory: %w", err)
		}
		info, err := os.Stat(abs)
		if err != nil {
			if os.IsNotExist(err) {
				return "", notFoundError("project directory not found: %s", abs)
			}
			return "", err
		}
		if !info.IsDir() {
			return "", usageError("%s", translator.Text(i18n.ProjectNotDirectory, abs))
		}
		return abs, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", nil
	}
	if root, err := project.FindRoot(cwd); err == nil {
		return root, nil
	}
	return cwd, nil
}

func renderResolveResult(w io.Writer, res resolve.Result) error {
	fmt.Fprintf(w, "Query:  %s (%s)\n", humanText(res.Query), res.QueryKind)
	fmt.Fprintf(w, "Status: %s (%d match(es))\n", res.Status, len(res.Matches))
	for i, m := range res.Matches {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintln(w)
		if len(res.Matches) > 1 {
			fmt.Fprintf(w, "[%d] %s", i+1, humanText(m.Kind))
		} else {
			fmt.Fprintf(w, "Kind:       %s", humanText(m.Kind))
		}
		if m.ID != "" {
			if len(res.Matches) > 1 {
				fmt.Fprintf(w, " %s", humanText(m.ID))
			} else {
				fmt.Fprintf(w, "\nID:         %s", humanText(m.ID))
			}
		}
		fmt.Fprintln(w)
		fmt.Fprintf(w, "Name:       %s\n", humanText(m.Name))
		if m.Source != "" {
			fmt.Fprintf(w, "Source:     %s\n", humanText(m.Source))
		}
		fmt.Fprintf(w, "Ownership:  %s (managed=%t, editable=%t)\n", m.Ownership, m.Managed, m.Editable)
		fmt.Fprintf(w, "SourcePath: %s\n", humanText(m.SourcePath))
		if m.SkillFile != "" {
			fmt.Fprintf(w, "SkillFile:  %s\n", humanText(m.SkillFile))
		}
		if m.RemoteURL != "" {
			fmt.Fprintf(w, "RemoteURL:  %s\n", humanText(m.RemoteURL))
		}
		if len(m.ActiveProjections) == 0 {
			fmt.Fprintln(w, "Projections: (none)")
		} else {
			fmt.Fprintln(w, "Projections:")
			tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "  CLIENT\tSCOPE\tMODE\tSTALE\tMODIFIED\tPATH")
			for _, p := range m.ActiveProjections {
				fmt.Fprintf(tw, "  %s\t%s\t%s\t%t\t%t\t%s\n", p.Client, p.Scope, p.Mode, p.Stale, p.Modified, humanText(p.Path))
			}
			if err := tw.Flush(); err != nil {
				return err
			}
		}
		fmt.Fprintf(w, "NextAction: %s\n", humanText(m.NextAction))
	}
	return nil
}
