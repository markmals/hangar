package registry

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// recorder is a tree whose commands only record the invocation they parsed.
type recorder struct {
	root    *cobra.Command
	ran     *Invocation
	version bool
}

func newRecorder() *recorder {
	r := &recorder{}
	r.root = Tree(Actions{
		Run: func(_ *cobra.Command, in Invocation) error {
			r.ran = &in
			return nil
		},
		Version: func(*cobra.Command) error {
			r.version = true
			return nil
		},
	})
	r.root.SetOut(io.Discard)
	r.root.SetErr(io.Discard)
	return r
}

func (r *recorder) run(args ...string) error {
	r.root.SetArgs(args)
	return r.root.Execute()
}

// commandWords splits an example command line as a shell would, dropping the
// program name and stopping at a redirection.
func commandWords(t *testing.T, line string) []string {
	t.Helper()
	var words []string
	var word strings.Builder
	inWord := false
	var quote rune
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(r)
		case r == '"' || r == '\'':
			quote, inWord = r, true
		case r == ' ':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		case r == '<' || r == '>' || r == '|':
			return words[1:]
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		t.Fatalf("unterminated quote in %q", line)
	}
	if inWord {
		words = append(words, word.String())
	}
	if len(words) == 0 || words[0] != "hangar" {
		t.Fatalf("example %q does not start with hangar", line)
	}
	return words[1:]
}

func leaves(root *cobra.Command) map[string]*cobra.Command {
	found := map[string]*cobra.Command{}
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		for _, child := range c.Commands() {
			if child.Hidden {
				continue
			}
			if child.HasSubCommands() {
				walk(child)
				continue
			}
			path := strings.TrimPrefix(child.CommandPath(), root.Name()+" ")
			found[strings.ReplaceAll(path, " ", ".")] = child
		}
	}
	walk(root)
	return found
}

func TestTreeHasExactlyTheDeclaredCommands(t *testing.T) {
	got := leaves(newRecorder().root)
	for _, c := range Commands() {
		if _, ok := got[c.ID]; !ok {
			t.Errorf("declared %s is not in the tree", c.ID)
		}
		delete(got, c.ID)
	}
	for id := range got {
		t.Errorf("the tree has %s, which is not declared", id)
	}
}

func TestTreeGroupsCarryTheirDeclaredSummaries(t *testing.T) {
	root := newRecorder().root
	for _, g := range Groups() {
		cmd, _, err := root.Find([]string{g.Name})
		if err != nil || cmd.Name() != g.Name {
			t.Errorf("group %s is not in the tree", g.Name)
			continue
		}
		if cmd.Short != g.Summary {
			t.Errorf("group %s: summary %q, want %q", g.Name, cmd.Short, g.Summary)
		}
	}
}

func declaredDefault(f Flag) string {
	switch {
	case f.Default == nil && f.Kind == Boolean:
		return "false"
	case f.Default == nil && f.Kind == Integer:
		return "0"
	case f.Default == nil:
		return ""
	case f.Kind == Duration:
		d, err := time.ParseDuration(f.Default.(string))
		if err != nil {
			panic(err)
		}
		return d.String()
	default:
		return fmt.Sprint(f.Default)
	}
}

var pflagTypes = map[Kind]string{String: "string", Integer: "int", Boolean: "bool", Duration: "duration"}

func TestTreeFlagsMatchTheDeclarations(t *testing.T) {
	got := leaves(newRecorder().root)
	for _, c := range Commands() {
		cmd := got[c.ID]
		if cmd == nil {
			continue
		}
		want := slices.Clone(c.Flags)
		if c.Runs == Host {
			want = append(want, HostFlag)
		}
		var names []string
		cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
			if f.Name != "help" {
				names = append(names, f.Name)
			}
		})
		var wantNames []string
		for _, f := range want {
			wantNames = append(wantNames, f.Name)
			flag := cmd.Flags().Lookup(f.Name)
			if flag == nil {
				continue
			}
			if flag.Value.Type() != pflagTypes[f.Kind] {
				t.Errorf("%s --%s: type %s, want %s", c.ID, f.Name, flag.Value.Type(), f.Kind)
			}
			if flag.DefValue != declaredDefault(f) {
				t.Errorf("%s --%s: default %q, want %q", c.ID, f.Name, flag.DefValue, declaredDefault(f))
			}
		}
		slices.Sort(names)
		slices.Sort(wantNames)
		if !slices.Equal(names, wantNames) {
			t.Errorf("%s: flags %v, want %v", c.ID, names, wantNames)
		}
	}
}

func TestGlobalFlagsAreAcceptedByEveryCommand(t *testing.T) {
	got := leaves(newRecorder().root)
	for _, c := range Commands() {
		for _, f := range GlobalFlags() {
			flag := got[c.ID].InheritedFlags().Lookup(f.Name)
			if flag == nil {
				t.Errorf("%s does not accept --%s", c.ID, f.Name)
				continue
			}
			if flag.DefValue != declaredDefault(f) {
				t.Errorf("--%s: default %q, want %q", f.Name, flag.DefValue, declaredDefault(f))
			}
		}
	}
}

func TestEveryExampleCommandParses(t *testing.T) {
	for _, c := range Commands() {
		for _, ex := range c.Examples {
			r := newRecorder()
			if err := r.run(commandWords(t, ex.Command)...); err != nil {
				t.Errorf("%s: example %q: %v", c.ID, ex.Command, err)
				continue
			}
			if r.ran == nil || r.ran.Command.ID != c.ID {
				t.Errorf("example %q did not run %s", ex.Command, c.ID)
			}
		}
	}
}

func TestAGroupWithoutAnOperationPrintsItsHelp(t *testing.T) {
	r := newRecorder()
	if err := r.run("repos"); err != nil {
		t.Errorf("hangar repos: %v", err)
	}
	if r.ran != nil {
		t.Error("hangar repos ran a command")
	}
}

func TestVersionFlagRunsTheVersionAction(t *testing.T) {
	r := newRecorder()
	if err := r.run("--version"); err != nil {
		t.Fatal(err)
	}
	if !r.version {
		t.Error("--version did not run the version action")
	}
}

func TestInvocationCarriesTypedFlagValues(t *testing.T) {
	r := newRecorder()
	if err := r.run("repos", "disable", "markmals/ref", "--wait", "--timeout", "90s", "--host", "tangerine"); err != nil {
		t.Fatal(err)
	}
	in := r.ran
	if in.Arg("owner/repo") != "markmals/ref" || !in.Bool("wait") || in.Duration("timeout") != 90*time.Second || in.String("host") != "tangerine" || in.Bool("dry-run") {
		t.Errorf("invocation = %+v", in)
	}
	if !in.Changed("timeout") || in.Changed("dry-run") {
		t.Error("Changed does not report which flags were given")
	}
	if in.Output() != "json" {
		t.Errorf("output = %q, want json", in.Output())
	}
}
