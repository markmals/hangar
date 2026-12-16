package cli

// handlers carry out each declared command, by registry ID. A drift test
// keeps the two in step.
var handlers = map[string]handler{
	"cli.search":     cliSearch,
	"schema":         schema,
	"docs.search":    docsSearch,
	"docs.show":      docsShow,
	"context.show":   contextShow,
	"hosts.add":      hostsAdd,
	"hosts.list":     hostsList,
	"hosts.get":      hostsGet,
	"hosts.remove":   hostsRemove,
	"keys.add":       keysAdd,
	"keys.list":      keysList,
	"keys.remove":    keysRemove,
	"repos.list":     reposList,
	"repos.get":      reposGet,
	"repos.enable":   reposEnable,
	"repos.disable":  reposDisable,
	"jobs.list":      jobsList,
	"service.status": serviceStatus,
	"service.run":    serviceRun,
	"host.check":     hostCheck,
	"image.build":    imageBuild,
	"image.get":      imageGet,
}
