package registry

import (
	"encoding/json"

	"github.com/markmals/hangar/internal/failure"
)

// CommandSchema is one command's complete contract, as `schema` prints it.
type CommandSchema struct {
	ID          string            `json:"id"`
	Command     string            `json:"command"`
	Summary     string            `json:"summary"`
	Description string            `json:"description"`
	Arguments   []ArgSchema       `json:"arguments"`
	Flags       []FlagSchema      `json:"flags"`
	Runs        Location          `json:"runs"`
	Fanout      bool              `json:"fanout"`
	Mutates     bool              `json:"mutates"`
	Effects     string            `json:"effects"`
	DryRun      *string           `json:"dryRun"`
	Idempotency string            `json:"idempotency"`
	Requires    []string          `json:"requires"`
	Errors      []ErrorCaseSchema `json:"errors"`
	Examples    []ExampleSchema   `json:"examples"`
	Result      map[string]any    `json:"result"`
}

// ArgSchema is a positional argument's contract.
type ArgSchema struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Variadic    bool   `json:"variadic"`
	Pattern     string `json:"pattern,omitempty"`
}

// FlagSchema is a flag's contract.
type FlagSchema struct {
	Name        string   `json:"name"`
	Type        Kind     `json:"type"`
	Description string   `json:"description"`
	Default     any      `json:"default,omitempty"`
	Required    bool     `json:"required"`
	Minimum     *int     `json:"minimum,omitempty"`
	Maximum     *int     `json:"maximum,omitempty"`
	Enum        []string `json:"enum,omitempty"`
}

// ErrorCaseSchema is a failure the command can report.
type ErrorCaseSchema struct {
	Code failure.Code `json:"code"`
	When string       `json:"when"`
}

// ExampleSchema is an executable example and what it prints.
type ExampleSchema struct {
	Description string          `json:"description"`
	Command     string          `json:"command"`
	Result      json.RawMessage `json:"result,omitempty"`
	Error       json.RawMessage `json:"error,omitempty"`
}

// Describe is the command's complete contract, its result schema resolved.
func Describe(c Command) (CommandSchema, error) {
	result, err := OutputSchema(c)
	if err != nil {
		return CommandSchema{}, err
	}
	schema := CommandSchema{
		ID: c.ID, Command: c.Usage(), Summary: c.Summary, Description: c.Description,
		Arguments: []ArgSchema{}, Flags: []FlagSchema{}, Runs: c.Runs, Fanout: c.Fanout,
		Mutates: c.Mutates, Effects: c.Effects, Idempotency: c.Idempotency,
		Requires: append([]string{}, c.Requires...), Errors: []ErrorCaseSchema{}, Examples: []ExampleSchema{},
		Result: result,
	}
	if c.DryRun != "" {
		schema.DryRun = &c.DryRun
	}
	for _, a := range c.Args {
		schema.Arguments = append(schema.Arguments, ArgSchema(a))
	}
	for _, f := range c.ownFlags() {
		schema.Flags = append(schema.Flags, FlagSchema{
			Name: f.Name, Type: f.Kind, Description: f.Description, Default: f.Default,
			Required: f.Required, Minimum: f.Minimum, Maximum: f.Maximum, Enum: f.Enum,
		})
	}
	for _, e := range c.Errors {
		schema.Errors = append(schema.Errors, ErrorCaseSchema(e))
	}
	for _, ex := range c.Examples {
		schema.Examples = append(schema.Examples, ExampleSchema{
			Description: ex.Description, Command: ex.Command,
			Result: rawOrNil(ex.Result), Error: rawOrNil(ex.Error),
		})
	}
	return schema, nil
}

func rawOrNil(text string) json.RawMessage {
	if text == "" {
		return nil
	}
	return json.RawMessage(text)
}
