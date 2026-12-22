# hangar

Use Workbench for process decisions the human leaves open. Their explicit instructions in this conversation take precedence over all Workbench guidance, including the setup steps below.

Workbench loads from `.workbench`, a gitignored link that `mise install` restores: when `.workbench` is missing or dangling, the harness loads no Workbench content and tasks that call `workbench` fail.

This file holds only what is true of this project. The process itself comes from the Workbench package.

## First-run setup

Before any other work, check that `.workbench/rules/workbench.md` exists. When it is missing or dangling, or `workbench` is not on `PATH`, this machine is not set up for the project yet:

1. Run `./scripts/bootstrap`. It installs mise if it is missing, trusts `mise.toml`, runs `mise install` (which links `.workbench`) and `mise run setup`, and finishes with `workbench project doctor`. Run without a terminal, it never edits the human's shell startup files.
2. Read what `workbench project doctor` reported. If `agent-shell-path` failed, ask the human before running `./scripts/bootstrap --configure-shell`, or show them the lines its fix gives. If `gh-auth` warned, walk them through `gh auth login`. `mise run doctor` checks again.
3. Stay in this session: read `.workbench/rules/workbench.md` now and follow it, reading each skill it names from `.workbench/skills/<name>/SKILL.md`. Orient with `workbench workflow status`, or `mise exec -- workbench workflow status` while `workbench` is not on this shell's `PATH`.
4. Tell the human that `/reload-plugins` in Claude Code or Oh My Pi (`/restart` in Oh My Pi if that is not enough) loads Workbench's skills and contract without losing this conversation, and that in other harnesses a new session does.

Harnesses without a Workbench plugin declaration, such as Codex, Cursor, or GitHub Copilot, do not load Workbench themselves: read `.workbench/rules/workbench.md` and the skills in `.workbench/skills/` directly.

## Purpose and layout

`hangar` runs the GitHub Actions jobs of Mark's private repositories on Mark's own machines, starting with tangerine, an always-on Ubuntu x64 host on Mark's tailnet; [`VISION.md`](VISION.md) says why. It is an agent-first command-line tool and a service: an unfamiliar agent discovers, inspects, previews, runs and verifies every operation from the installed binary. `.agents/skills/designing-agent-first-clis` is the CLI contract; read it before designing or changing a command.

One Go binary is both. `hangar service run` (systemd, user `hangar`) holds one scale set session per enrolled repository, shares the pool's job slots among them, and starts one container per acquired job. Every other command is a thin client of the service's API, over the local Unix socket or, from another machine, through the service's own Wish SSH server. Go was chosen for GitHub's scale set client: [decision 0001](decisions/0001-go-core-and-swift-engines.md).

Where things live, and who owns each fact:

- `openapi.yaml`: the service API, the contract between a machine's command and a host's service. `mise run generate` turns it into `internal/api/api.gen.go` (gitignored); `mise run api:compat` fails on a change that could break an older client.
- `internal/registry`: every command declared once (arguments, flags, effects, errors, examples, result schema). The command tree, help, `schema`, `cli search` and `docs/cli.md` derive from it; `mise run docs:cli` regenerates `docs/cli.md`.
- `deploy/config.toml`: the service configuration reference, installed as `/etc/hangar/config.toml`.
- `internal/service`, `internal/state`: scale set sessions, capacity, the privacy re-check, runners, enrollment, and the SQLite state. `internal/github`: the REST and scale set adapters. `internal/engine`: the engine interface; `internal/engine/docker`: the one engine. `internal/sshserver`, `internal/listen`, `internal/transport`, `internal/hosts`: how commands reach a service. `internal/cli`: the command's handlers. `internal/serve`: wiring for `service run`.
- `deploy/`: the runner image's Dockerfile, the nftables rules, the systemd units, the sysusers entry, the nfpm package, the apt repository's public signing key (`deploy/apt/hangar.asc`), the GitHub App manifest and the preview instance.
- `guides/`: [setting up a host](guides/setting-up-a-host.md) and [enrolling a repository](guides/enrolling-a-repository.md).

## Commands

- `mise run setup`, `check`, `fmt`, `status`, `validate`: the Workbench task interface. `check` generates the API, runs hk (gofmt, go vet, dprint, actionlint), validates the records, runs `go test ./...` and checks API compatibility.
- `mise run test -- <packages>`: the Go suite or part of it. Tests that need a Docker daemon skip themselves, and say so, where none answers; on a Mac, `colima start` provides one.
- `mise run build`: `build/linux-amd64/hangar` and `build/darwin-arm64/hangar`. `mise run package`: the `.deb` and the release archives in `build/`.
- `mise run deploy -- tangerine`: install the built `.deb` on a host over SSH and restart the service.
- `mise run release`: Knope's release, run by `release.yml` after the release pull request merges. It first stages the packages and a flat apt index signed with `APT_SIGNING_KEY` in `build/release/` (`mise run release:assets`, Linux only), so the latest release is an apt repository.

## Platform rules and preview

- Never enroll or serve a public repository: a self-hosted runner on a public repository runs any fork's pull request on Mark's hardware.
- Never put a GitHub credential in a command argument, a plan, a log line or a result.
- Every job runs in its own container, removed when the job ends, on the `hangar-runners` network, which reaches the internet and nothing else: never mount a host path, a volume or the Docker socket into a runner, and never share anything between jobs.
- Keys reach a service over SSH only after `hangar keys add` on the host itself; never add a way for a key to authorize another.
- The repository is public under the MIT License: `LICENSE`, `license: MIT` in `deploy/nfpm.yaml`, and the `## License` section of `README.md`. Never use another license.
- Because the repository is public, hangar never serves it: keep it out of the pool, and its jobs run on GitHub's runners.

To exercise a change the way a human reviews it, install the pull request's build on tangerine as a second instance beside production: `mise run preview:install -- tangerine` installs the `.deb` and starts `hangar-preview` (the first install stops and says so until the App's key is at `/etc/hangar-preview/credentials/github-app-key` and its IDs are in `/etc/hangar-preview/config.toml`), with pool label `tangerine-preview`, one job slot, its own socket (`/run/hangar-preview/hangar.sock`, used by the `hangar-preview` wrapper on the host), its own state, and SSH on port 2223. Authorize a key with `hangar-preview keys add` on tangerine, record the preview on the Mac with `hangar hosts add tangerine-preview --address tangerine --port 2223`, enroll the private scratch repository `markmals/hangar-sandbox`, push to it, and watch `hangar jobs list --host tangerine-preview`. `mise run preview:remove -- tangerine` removes the instance; take the sandbox out first so its scale set goes too, and forget the host with `hangar hosts remove tangerine-preview`.
