// Package hangar holds the files built into the hangar binary: the Markdown
// documents `docs search` and `docs show` read, and the runner image's
// Dockerfile.
package hangar

import "embed"

// Docs are the shipped Markdown documents, addressed by their repository
// paths, such as guides/enrolling-a-repository.md.
//
//go:embed VISION.md guides/*.md policies/*.md decisions/*.md docs/cli.md
var Docs embed.FS

// OpenAPI is the service API's description, openapi.yaml. `schema` resolves
// a command's result schema against its components.
//
//go:embed openapi.yaml
var OpenAPI []byte

// RunnerDockerfile builds the runner image every job starts from.
//
//go:embed deploy/runner/Dockerfile
var RunnerDockerfile []byte
