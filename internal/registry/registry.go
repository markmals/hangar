// Package registry declares every hangar command once: its arguments, flags,
// defaults and bounds, where it runs, what it changes, its dry-run and
// idempotency semantics, its errors, its examples and its result schema. The
// command tree, help, `schema`, `cli search` and docs/cli.md are all derived
// from these declarations; drift tests fail when they disagree.
package registry

import (
	"slices"
	"strings"

	"github.com/markmals/hangar/internal/failure"
)

// Location says where a command runs.
type Location string

const (
	// Local commands run on this machine and need no service.
	Local Location = "local"
	// Host commands go to a host's service, chosen with --host.
	Host Location = "host"
	// LocalService commands go only to the service on this machine, through
	// its socket.
	LocalService Location = "local-service"
)

// Kind is a flag's value type.
type Kind string

const (
	String   Kind = "string"
	Integer  Kind = "integer"
	Boolean  Kind = "boolean"
	Duration Kind = "duration"
)

// Arg is a positional argument.
type Arg struct {
	Name        string
	Description string
	// Variadic arguments take every remaining word, joined by spaces.
	Variadic bool
	// Pattern, when set, is a regular expression the value must match.
	Pattern string
}

// Flag is a named option.
type Flag struct {
	Name        string
	Kind        Kind
	Description string
	// Default is the value used when the flag is absent; nil means none.
	Default  any
	Required bool
	// Minimum and Maximum bound integer flags; nil means unbounded.
	Minimum *int
	Maximum *int
	// Enum lists the only accepted values of a string flag.
	Enum []string
}

// ErrorCase is a failure a command can report and when.
type ErrorCase struct {
	Code failure.Code
	When string
}

// Example is an executable command line and what it prints. Exactly one of
// Result (stdout, exit 0) and Error (stderr, nonzero exit) is set, and either
// obeys the same schema as the command's runtime output.
type Example struct {
	Description string
	Command     string
	Result      string
	Error       string
}

// Command is one operation's complete contract.
type Command struct {
	// ID is the command path joined by dots: "repos.enable".
	ID          string
	Summary     string
	Description string
	// Keywords help `cli search` match intents phrased in other words.
	Keywords []string
	Args     []Arg
	Flags    []Flag
	Runs     Location
	// Fanout is set on reads that, without --host, ask every known host and
	// label each item with its host.
	Fanout  bool
	Mutates bool
	// Effects says what the command changes and where; "None." for reads.
	Effects string
	// DryRun says what --dry-run validates and what it cannot predict. It is
	// set exactly when the command has a --dry-run flag, which every mutating
	// command but `service run` has.
	DryRun      string
	Idempotency string
	Requires    []string
	Errors      []ErrorCase
	Examples    []Example
	// Result names the result's schema: a component of openapi.yaml or one of
	// the command's own schemas (LocalSchemas).
	Result string
}

// Path is the command's words: ["repos", "enable"].
func (c Command) Path() []string { return strings.Split(c.ID, ".") }

// Name is the command as typed after "hangar": "repos enable".
func (c Command) Name() string { return strings.ReplaceAll(c.ID, ".", " ") }

// Flag returns the command's flag with the name.
func (c Command) Flag(name string) (Flag, bool) {
	i := slices.IndexFunc(c.Flags, func(f Flag) bool { return f.Name == name })
	if i < 0 {
		return Flag{}, false
	}
	return c.Flags[i], true
}

// Group is a resource whose operations share a command prefix.
type Group struct {
	Name    string
	Summary string
}

// Lookup returns the command with the ID.
func Lookup(id string) (Command, bool) {
	i := slices.IndexFunc(commands, func(c Command) bool { return c.ID == id })
	if i < 0 {
		return Command{}, false
	}
	return commands[i], true
}

// Commands returns every command in declaration order.
func Commands() []Command { return slices.Clone(commands) }

// Groups returns every resource group in declaration order.
func Groups() []Group { return slices.Clone(groups) }

// GlobalFlags are accepted by every command.
func GlobalFlags() []Flag { return slices.Clone(globalFlags) }

// HostFlag is added to every Host command.
var HostFlag = Flag{
	Name:        "host",
	Kind:        String,
	Description: "The host to run on: a name from `hosts list`, or `local` for this machine's service. Defaults to $HANGAR_HOST, then the only known host.",
}

var globalFlags = []Flag{
	{
		Name:        "output",
		Kind:        String,
		Description: "Result format. JSON whatever the terminal; `text` is for people and its layout is not a contract.",
		Default:     "json",
		Enum:        []string{"json", "text"},
	},
}
