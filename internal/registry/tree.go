package registry

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Actions carry out what the tree parses.
type Actions struct {
	// Run carries out a command whose arguments and flags passed validation.
	Run func(cmd *cobra.Command, in Invocation) error
	// Version prints this build's version for `hangar --version`.
	Version func(cmd *cobra.Command) error
}

// Invocation is one validated command line.
type Invocation struct {
	Command Command
	args    map[string]string
	flags   *pflag.FlagSet
}

// Arg is the value of the declared argument with the name.
func (in Invocation) Arg(name string) string { return in.args[name] }

// String is the value of a string flag.
func (in Invocation) String(name string) string { return must(in.flags.GetString(name)) }

// Int is the value of an integer flag.
func (in Invocation) Int(name string) int { return must(in.flags.GetInt(name)) }

// Bool is the value of a boolean flag.
func (in Invocation) Bool(name string) bool { return must(in.flags.GetBool(name)) }

// Duration is the value of a duration flag.
func (in Invocation) Duration(name string) time.Duration { return must(in.flags.GetDuration(name)) }

// Changed reports whether the flag was given on the command line.
func (in Invocation) Changed(name string) bool { return in.flags.Changed(name) }

// Output is the --output format.
func (in Invocation) Output() string { return in.String("output") }

// must panics when a handler reads a flag its command does not declare with
// that type, which is a bug the handler drift tests catch.
func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

const idAnnotation = "hangar.id"

const orientation = `hangar runs the GitHub Actions jobs of private repositories on your own machines,
one single-use runner per job.

Every command prints JSON on stdout, whatever the terminal, and a failure as one
JSON error on stderr. Every command that changes something previews with --dry-run.`

const discovery = `# Rank the commands that fit a task
hangar cli search "run a repository's jobs on tangerine"
# One command's complete contract: arguments, flags, effects, errors, result schema
hangar schema repos enable
# Search the shipped guides, policies, decisions and reference
hangar docs search "workflow variable"
# The known hosts, which one a command would use, and whether each answers
hangar context show
# This build's version
hangar --version`

// Tree is the command tree the declarations describe. Usage errors are
// INVALID_ARGUMENT failures; the tree prints nothing for them.
func Tree(actions Actions) *cobra.Command {
	cobra.EnableCommandSorting = false
	root := &cobra.Command{
		Use:           "hangar",
		Short:         "Run private repositories' GitHub Actions jobs on your own machines",
		Long:          orientation,
		Example:       discovery,
		Args:          cobra.ArbitraryArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if version, _ := cmd.Flags().GetBool("version"); version && len(args) == 0 {
				if err := validateGlobals(cmd); err != nil {
					return err
				}
				return actions.Version(cmd)
			}
			return groupRun(cmd, args)
		},
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetFlagErrorFunc(flagError)
	for _, f := range globalFlags {
		addFlag(root.PersistentFlags(), f)
	}
	root.Flags().Bool("version", false, "Print this build's version, commit and API version.")
	parents := map[string]*cobra.Command{}
	for _, c := range commands {
		parent := root
		if path := c.Path(); len(path) > 1 {
			parent = groupCommand(root, parents, path[0])
		}
		parent.AddCommand(leaf(c, actions))
	}
	root.InitDefaultHelpCmd()
	for _, child := range root.Commands() {
		if child.Name() == "help" {
			child.Hidden = true
		}
	}
	return root
}

func groupCommand(root *cobra.Command, parents map[string]*cobra.Command, name string) *cobra.Command {
	if parent, ok := parents[name]; ok {
		return parent
	}
	parent := &cobra.Command{Use: name, Args: cobra.ArbitraryArgs, RunE: groupRun}
	for _, g := range groups {
		if g.Name == name {
			parent.Short = g.Summary
		}
	}
	parents[name] = parent
	root.AddCommand(parent)
	return parent
}

// groupRun prints a group's help, or fails for words naming no command.
func groupRun(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return unknownCommand(cmd, args)
	}
	return cmd.Help()
}

func leaf(c Command, actions Actions) *cobra.Command {
	cmd := &cobra.Command{
		Use:         c.Path()[len(c.Path())-1] + strings.TrimPrefix(c.Usage(), "hangar "+c.Name()),
		Short:       c.Summary,
		Long:        c.Summary + ".\n\n" + c.Description + "\n\nThe complete contract: hangar schema " + c.Name(),
		Example:     examples(c),
		Annotations: map[string]string{idAnnotation: c.ID},
		Args: func(cmd *cobra.Command, args []string) error {
			return validate(cmd, c, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return actions.Run(cmd, Invocation{Command: c, args: argValues(c, args), flags: cmd.Flags()})
		},
	}
	for _, f := range c.ownFlags() {
		addFlag(cmd.Flags(), f)
	}
	return cmd
}

func examples(c Command) string {
	var lines []string
	for _, ex := range c.Examples {
		lines = append(lines, "# "+ex.Description, ex.Command)
	}
	return strings.Join(lines, "\n")
}

// declared returns the declaration behind a leaf of the tree.
func declared(cmd *cobra.Command) (Command, bool) {
	return Lookup(cmd.Annotations[idAnnotation])
}

func addFlag(flags *pflag.FlagSet, f Flag) {
	help := flagHelp(f)
	switch f.Kind {
	case String:
		value, _ := f.Default.(string)
		flags.String(f.Name, value, help)
	case Integer:
		value, _ := f.Default.(int)
		flags.Int(f.Name, value, help)
	case Boolean:
		value, _ := f.Default.(bool)
		flags.Bool(f.Name, value, help)
	case Duration:
		text, _ := f.Default.(string)
		value, err := time.ParseDuration(text)
		if err != nil && text != "" {
			panic(fmt.Sprintf("flag --%s: default %q is not a duration", f.Name, text))
		}
		flags.Duration(f.Name, value, help)
	default:
		panic(fmt.Sprintf("flag --%s: unknown kind %q", f.Name, f.Kind))
	}
}

func flagHelp(f Flag) string {
	help := f.Description
	if f.Required {
		help += " Required."
	}
	if f.Minimum != nil || f.Maximum != nil {
		help += " " + strings.ToUpper(bounds(f)[:1]) + bounds(f)[1:] + "."
	}
	if len(f.Enum) > 0 {
		help += " One of " + strings.Join(f.Enum, ", ") + "."
	}
	return help
}
