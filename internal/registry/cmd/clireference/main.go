// Command clireference prints docs/cli.md, the command reference generated
// from the registry: `mise run docs:cli`.
package main

import (
	"fmt"

	"github.com/markmals/hangar/internal/registry"
)

func main() {
	fmt.Print(registry.Reference())
}
