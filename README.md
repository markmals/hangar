# Hangar

Hangar runs the GitHub Actions jobs of private repositories on machines you already own. It registers each repository or organization with GitHub's runner scale set service, starts a fresh single-use runner for every job GitHub assigns, and is driven by a command-line interface built for coding agents first.

It is not built yet. [`VISION.md`](VISION.md) says what it is for, and [`proposals/`](proposals/) holds the design of its first version.

## Develop

Prerequisites: [Mise](https://mise.jdx.dev) 2026.11.9 or newer. It installs Workbench, hk, Beads, dprint and the other tools `mise.toml` pins.

```sh
mise trust && mise install
mise run setup            # Beads, git hooks
mise run check            # the gate CI runs: formatting, workflows, records
```
