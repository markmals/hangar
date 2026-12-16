package registry

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/markmals/hangar/internal/failure"
)

// Usage is the command line that runs the command, with a placeholder for
// each argument and each required flag: "hangar hosts add <name> --address
// <address>".
func (c Command) Usage() string {
	words := []string{"hangar", c.Name()}
	for _, a := range c.Args {
		placeholder := "<" + a.Name + ">"
		if a.Variadic {
			placeholder += "..."
		}
		words = append(words, placeholder)
	}
	for _, f := range c.Flags {
		if f.Required {
			words = append(words, "--"+f.Name, "<"+f.Name+">")
		}
	}
	return strings.Join(words, " ")
}

// ownFlags are the command's flags, --host included where it applies.
func (c Command) ownFlags() []Flag {
	flags := slices.Clone(c.Flags)
	if c.Runs == Host {
		flags = append(flags, HostFlag)
	}
	return flags
}

// acceptedFlags are every flag the command takes, global ones included.
func (c Command) acceptedFlags() []Flag { return append(c.ownFlags(), globalFlags...) }

func usageError(c Command, format string, args ...any) *failure.Error {
	return forCommand(failure.New(failure.InvalidArgument, format, args...), c)
}

func forCommand(failed *failure.Error, c Command) *failure.Error {
	return failed.With("command", c.Name()).Suggest("hangar schema " + c.Name())
}

// validate checks a parsed command line against the declaration, so every
// usage error is INVALID_ARGUMENT with the same repair.
func validate(cmd *cobra.Command, c Command, args []string) error {
	if err := validateArgs(c, args); err != nil {
		return err
	}
	for _, f := range c.acceptedFlags() {
		if failed := checkFlag(f, cmd.Flags().Lookup(f.Name)); failed != nil {
			return forCommand(failed, c)
		}
	}
	return nil
}

// validateGlobals checks the global flags of `hangar --version`.
func validateGlobals(cmd *cobra.Command) error {
	for _, f := range globalFlags {
		if failed := checkFlag(f, cmd.Flags().Lookup(f.Name)); failed != nil {
			return failed.Suggest("hangar --help")
		}
	}
	return nil
}

func validateArgs(c Command, args []string) error {
	values := argValues(c, args)
	for _, a := range c.Args {
		value := values[a.Name]
		if value == "" {
			return usageError(c, "%s needs <%s>: %s", c.Name(), a.Name, a.Description).With("argument", a.Name)
		}
		if a.Pattern != "" && !regexp.MustCompile(a.Pattern).MatchString(value) {
			return usageError(c, "<%s> %q does not match %s", a.Name, value, a.Pattern).
				With("argument", a.Name).With("value", value).With("pattern", a.Pattern)
		}
	}
	variadic := len(c.Args) > 0 && c.Args[len(c.Args)-1].Variadic
	if !variadic && len(args) > len(c.Args) {
		surplus := args[len(c.Args):]
		return usageError(c, "%s takes %s; unexpected %q", c.Name(), countArgs(len(c.Args)), strings.Join(surplus, " ")).
			With("unexpected", surplus)
	}
	return nil
}

func countArgs(n int) string {
	switch n {
	case 0:
		return "no arguments"
	case 1:
		return "1 argument"
	default:
		return strconv.Itoa(n) + " arguments"
	}
}

// argValues maps each declared argument to its value; a variadic argument
// takes every remaining word, joined by spaces.
func argValues(c Command, args []string) map[string]string {
	values := make(map[string]string, len(c.Args))
	for i, a := range c.Args {
		switch {
		case a.Variadic && i < len(args):
			values[a.Name] = strings.TrimSpace(strings.Join(args[i:], " "))
		case i < len(args):
			values[a.Name] = args[i]
		}
	}
	return values
}

func checkFlag(f Flag, flag *pflag.Flag) *failure.Error {
	value := flag.Value.String()
	if f.Required && value == "" {
		return failure.New(failure.InvalidArgument, "--%s is required: %s", f.Name, f.Description).With("flag", f.Name)
	}
	if f.Kind == Integer {
		n, _ := strconv.Atoi(value)
		if (f.Minimum != nil && n < *f.Minimum) || (f.Maximum != nil && n > *f.Maximum) {
			return failure.New(failure.InvalidArgument, "--%s must be %s; got %d", f.Name, bounds(f), n).
				With("flag", f.Name).With("value", n)
		}
	}
	if len(f.Enum) > 0 && !slices.Contains(f.Enum, value) {
		return failure.New(failure.InvalidArgument, "--%s must be one of %s; got %q", f.Name, strings.Join(f.Enum, ", "), value).
			With("flag", f.Name).With("value", value).With("allowed", f.Enum)
	}
	return nil
}

func bounds(f Flag) string {
	switch {
	case f.Minimum != nil && f.Maximum != nil:
		return fmt.Sprintf("from %d to %d", *f.Minimum, *f.Maximum)
	case f.Minimum != nil:
		return fmt.Sprintf("at least %d", *f.Minimum)
	default:
		return fmt.Sprintf("at most %d", *f.Maximum)
	}
}
