// Package cli is the hangar command: the registry's command tree under Fang,
// with a handler for every declared command.
package cli

import (
	"context"
	"encoding/json"
	"io"
	"runtime/debug"
	"time"

	"charm.land/fang/v2"
	"github.com/spf13/cobra"

	"github.com/markmals/hangar/internal/buildinfo"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/registry"
)

// Env is everything a run takes from its process, so tests run the command
// in-process.
type Env struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Getenv func(key string) string
	// ConfigDir holds hosts.toml and known_hosts, ~/.config/hangar; empty
	// when this machine has no home directory.
	ConfigDir string
	// SSH is the ssh program and its leading arguments; nil runs "ssh".
	SSH []string
	// PollInterval is how often `repos disable --wait` reads the repository
	// back; zero is every 2 seconds.
	PollInterval time.Duration
}

// Run runs one command line and returns its exit status.
func Run(ctx context.Context, args []string, env Env) int {
	a := &app{env: env}
	root := registry.Tree(registry.Actions{Run: a.run, Version: a.version})
	root.SetArgs(args)
	root.SetIn(env.Stdin)
	root.SetOut(env.Stdout)
	root.SetErr(env.Stderr)
	err := fang.Execute(ctx, root,
		fang.WithoutVersion(),
		fang.WithoutManpage(),
		fang.WithoutCompletions(),
		fang.WithErrorHandler(printError),
	)
	if err != nil {
		return failure.As(err).Code.ExitStatus()
	}
	return 0
}

// app is one run's environment, shared by the handlers.
type app struct {
	env Env
}

// handler carries out one command. A nil result prints nothing.
type handler func(ctx context.Context, a *app, in registry.Invocation) (any, error)

func (a *app) run(cmd *cobra.Command, in registry.Invocation) (err error) {
	handle, ok := handlers[in.Command.ID]
	if !ok {
		return failure.New(failure.Internal, "%s has no handler", in.Command.Name())
	}
	// A panic would exit 2, which reads as INVALID_ARGUMENT; it is a bug.
	defer func() {
		if r := recover(); r != nil {
			err = failure.New(failure.Internal, "hangar %s failed: %v", in.Command.Name(), r).With("stack", string(debug.Stack()))
		}
	}()
	result, err := handle(cmd.Context(), a, in)
	if err != nil || result == nil {
		return err
	}
	return a.print(in.Output(), result)
}

type version struct {
	Version    string `json:"version"`
	Commit     string `json:"commit"`
	APIVersion int    `json:"apiVersion"`
}

func (a *app) version(cmd *cobra.Command) error {
	output, _ := cmd.Flags().GetString("output")
	return a.print(output, version{buildinfo.Version, buildinfo.Commit, buildinfo.APIVersion})
}

func (a *app) print(output string, result any) error {
	if output == "text" {
		return a.printText(result)
	}
	return writeJSON(a.env.Stdout, result)
}

func writeJSON(w io.Writer, v any) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(v)
}

// printError prints a failure as the one envelope on stderr, whatever
// --output says, because errors are a contract.
func printError(w io.Writer, _ fang.Styles, err error) {
	_ = writeJSON(w, failure.Envelope{Error: failure.As(err)})
}
