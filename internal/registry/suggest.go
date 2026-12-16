package registry

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/markmals/hangar/internal/failure"
)

// flagError turns pflag's parse errors into usage errors.
func flagError(cmd *cobra.Command, err error) error {
	failed := failure.New(failure.InvalidArgument, "%s", err.Error())
	var unknown *pflag.NotExistError
	var invalid *pflag.InvalidValueError
	var missing *pflag.ValueRequiredError
	switch {
	case errors.As(err, &unknown):
		name := unknown.GetSpecifiedName()
		failed.With("flag", name)
		if close := closeFlag(cmd, name); close != "" {
			failed.Suggest("Use --" + close)
		}
	case errors.As(err, &invalid):
		failed.With("flag", invalid.GetFlag().Name).With("value", invalid.GetValue())
	case errors.As(err, &missing):
		failed.With("flag", missing.GetFlag().Name)
	}
	if c, ok := declared(cmd); ok {
		return failed.With("command", c.Name()).Suggest("hangar schema " + c.Name())
	}
	return failed.Suggest(cmd.CommandPath() + " --help")
}

func closeFlag(cmd *cobra.Command, name string) string {
	best, bestDistance := "", 3
	visit := func(f *pflag.Flag) {
		if d := distance(name, f.Name); d < bestDistance {
			best, bestDistance = f.Name, d
		}
	}
	cmd.LocalFlags().VisitAll(visit)
	cmd.InheritedFlags().VisitAll(visit)
	return best
}

// unknownCommand reports words that name no command under cmd.
func unknownCommand(cmd *cobra.Command, args []string) error {
	words := append(strings.Fields(strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name())), args...)
	words = words[:min(len(words), 2)]
	name := strings.Join(words, " ")
	return failure.New(failure.InvalidArgument, "hangar has no command %q", name).
		With("command", name).
		Suggest(Suggest(words)...)
}

// Suggest names the commands closest to words, as `hangar schema` lines,
// then the `cli search` that finds more.
func Suggest(words []string) []string {
	var found []string
	add := func(c Command) {
		line := "hangar schema " + c.Name()
		if !slices.Contains(found, line) {
			found = append(found, line)
		}
	}
	for _, c := range commands {
		if closeWords(c.Path(), words) {
			add(c)
		}
	}
	if top := Search(strings.Join(words, " "), 1).Items; len(top) > 0 && top[0].Score > 0.5 {
		c, _ := Lookup(top[0].ID)
		add(c)
	}
	return append(found[:min(len(found), 3)], fmt.Sprintf("hangar cli search %q", strings.Join(words, " ")))
}

func closeWords(path, words []string) bool {
	if len(path) != len(words) {
		return false
	}
	for i := range path {
		if distance(path[i], words[i]) > 2 {
			return false
		}
	}
	return true
}

// distance is the Levenshtein distance between two words.
func distance(a, b string) int {
	x, y := []rune(a), []rune(b)
	previous := make([]int, len(y)+1)
	for j := range previous {
		previous[j] = j
	}
	for i := 1; i <= len(x); i++ {
		current := make([]int, len(y)+1)
		current[0] = i
		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			current[j] = min(previous[j]+1, current[j-1]+1, previous[j-1]+cost)
		}
		previous = current
	}
	return previous[len(y)]
}
