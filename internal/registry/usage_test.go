package registry

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/markmals/hangar/internal/failure"
)

// validArgs returns argument values that satisfy the command's declaration.
func validArgs(c Command) []string {
	var args []string
	for _, a := range c.Args {
		switch {
		case a.Pattern == repoPattern:
			args = append(args, "markmals/ref")
		default:
			args = append(args, "tangerine")
		}
	}
	return args
}

func requiredFlags(c Command) []string {
	var args []string
	for _, f := range c.Flags {
		if f.Required {
			args = append(args, "--"+f.Name, "x")
		}
	}
	return args
}

func wantUsageError(t *testing.T, c Command, err error, mention string) {
	t.Helper()
	if !failure.Is(err, failure.InvalidArgument) {
		t.Errorf("%s: got %v, want INVALID_ARGUMENT", c.ID, err)
		return
	}
	failed := failure.As(err)
	if !strings.Contains(failed.Message, mention) {
		t.Errorf("%s: message %q does not mention %q", c.ID, failed.Message, mention)
	}
	if !slices.Contains(failed.Suggestions, "hangar schema "+c.Name()) {
		t.Errorf("%s: suggestions %v lack `hangar schema %s`", c.ID, failed.Suggestions, c.Name())
	}
}

func TestMissingRequiredFlagsAreUsageErrors(t *testing.T) {
	for _, c := range Commands() {
		for _, f := range c.Flags {
			if !f.Required {
				continue
			}
			err := newRecorder().run(append(c.Path(), validArgs(c)...)...)
			wantUsageError(t, c, err, "--"+f.Name)
		}
	}
}

func TestIntegerFlagsOutsideTheirBoundsAreUsageErrors(t *testing.T) {
	for _, c := range Commands() {
		for _, f := range c.Flags {
			for _, bound := range []struct {
				limit *int
				step  int
			}{{f.Minimum, -1}, {f.Maximum, 1}} {
				if bound.limit == nil {
					continue
				}
				value := strconv.Itoa(*bound.limit + bound.step)
				args := append(append(c.Path(), validArgs(c)...), requiredFlags(c)...)
				err := newRecorder().run(append(args, "--"+f.Name, value)...)
				wantUsageError(t, c, err, "--"+f.Name)
			}
		}
	}
}

func TestValuesOutsideAnEnumAreUsageErrors(t *testing.T) {
	c, _ := Lookup("jobs.list")
	err := newRecorder().run("jobs", "list", "--output", "yaml")
	wantUsageError(t, c, err, "--output")
}

func TestArgumentsThatMissTheirPatternAreUsageErrors(t *testing.T) {
	for _, c := range Commands() {
		for _, a := range c.Args {
			if a.Pattern == "" {
				continue
			}
			args := append(append(c.Path(), "Not A Match!"), requiredFlags(c)...)
			err := newRecorder().run(args...)
			wantUsageError(t, c, err, a.Name)
		}
	}
}

func TestMissingArgumentsAreUsageErrors(t *testing.T) {
	for _, c := range Commands() {
		if len(c.Args) == 0 {
			continue
		}
		err := newRecorder().run(append(c.Path(), requiredFlags(c)...)...)
		wantUsageError(t, c, err, "<"+c.Args[0].Name+">")
	}
}

func TestExtraArgumentsAreUsageErrors(t *testing.T) {
	for _, c := range Commands() {
		if len(c.Args) > 0 && c.Args[len(c.Args)-1].Variadic {
			continue
		}
		args := append(append(c.Path(), validArgs(c)...), "surplus")
		err := newRecorder().run(append(args, requiredFlags(c)...)...)
		wantUsageError(t, c, err, "surplus")
	}
}

func TestBlankVariadicArgumentsAreUsageErrors(t *testing.T) {
	c, _ := Lookup("cli.search")
	err := newRecorder().run("cli", "search", "  ")
	wantUsageError(t, c, err, "<intent>")
}

func TestVariadicArgumentsJoinTheRemainingWords(t *testing.T) {
	r := newRecorder()
	if err := r.run("schema", "repos", "enable"); err != nil {
		t.Fatal(err)
	}
	if got := r.ran.Arg("command"); got != "repos enable" {
		t.Errorf("command = %q, want %q", got, "repos enable")
	}
}

func TestUnknownFlagsAreUsageErrorsNamingCloseFlags(t *testing.T) {
	c, _ := Lookup("repos.enable")
	err := newRecorder().run("repos", "enable", "markmals/ref", "--dryrun")
	wantUsageError(t, c, err, "--dryrun")
	if failed := failure.As(err); !slices.ContainsFunc(failed.Suggestions, func(s string) bool { return strings.Contains(s, "--dry-run") }) {
		t.Errorf("suggestions %v do not name --dry-run", failed.Suggestions)
	}
}

func TestBadFlagValuesAreUsageErrors(t *testing.T) {
	c, _ := Lookup("jobs.list")
	wantUsageError(t, c, newRecorder().run("jobs", "list", "--limit", "many"), "--limit")
	d, _ := Lookup("repos.disable")
	wantUsageError(t, d, newRecorder().run("repos", "disable", "markmals/ref", "--timeout", "soon"), "--timeout")
}

func TestUnknownCommandsAreUsageErrorsWithCloseCommands(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		suggest string
	}{
		{[]string{"repos", "enabel", "markmals/ref"}, "hangar schema repos enable"},
		{[]string{"repo", "list"}, "hangar schema repos list"},
		{[]string{"repos", "delete"}, "hangar schema repos disable"},
	} {
		err := newRecorder().run(tc.args...)
		if !failure.Is(err, failure.InvalidArgument) {
			t.Errorf("%v: got %v, want INVALID_ARGUMENT", tc.args, err)
			continue
		}
		if s := failure.As(err).Suggestions; !slices.Contains(s, tc.suggest) {
			t.Errorf("%v: suggestions %v lack %q", tc.args, s, tc.suggest)
		}
	}
}
