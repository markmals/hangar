# Hangar

Hangar runs the GitHub Actions jobs of private repositories on machines you already own. It registers each repository with GitHub's runner scale set service, starts a fresh single-use container for every job GitHub assigns, and is driven by a command-line interface built for coding agents first.

[`VISION.md`](VISION.md) says what it is for. [Setting up a host](guides/setting-up-a-host.md) installs the service, [enrolling a repository](guides/enrolling-a-repository.md) moves a repository's Linux jobs onto it, and the [command reference](docs/cli.md) is every command's contract. The installed binary carries the same: start with `hangar --help`, `hangar cli search "<task>"` and `hangar schema <command>`.

## Develop

Prerequisites: [Mise](https://mise.jdx.dev) 2026.11.9 or newer. It installs Go, Workbench, hk, Beads, dprint and the other tools `mise.toml` pins.

```sh
mise trust && mise install
mise run setup            # Beads, git hooks
mise run check            # the gate CI runs: formatting, vet, records, tests, API compatibility
mise run build            # build/linux-amd64/hangar and build/darwin-arm64/hangar
```

## License

MIT. See [LICENSE](LICENSE).
