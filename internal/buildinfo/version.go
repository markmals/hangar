// Package buildinfo identifies this build of hangar.
package buildinfo

// Version is hangar's release version. Knope rewrites this line when it
// prepares a release (knope.toml), so keep its exact form.
var Version = "0.0.0"

// Commit is the source revision, set at build time with -ldflags -X.
var Commit = "unknown"

// APIVersion is the major version of the service API (openapi.yaml) this build
// serves and speaks. A command refuses a service whose APIVersion differs.
const APIVersion = 1
