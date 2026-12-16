# hangar

This project follows the Workbench process. Workbench loads from `.workbench`, a gitignored link that `mise install` restores: when `.workbench` is missing or dangling, the harness loads no Workbench content and tasks that call `workbench` fail.

This file holds only what is true of this project. The process itself comes from the Workbench package.

## First-run setup

Before any other work, check that `.workbench/rules/workbench.md` exists. When it is missing or dangling, or `workbench` is not on `PATH`, this machine is not set up for the project yet:

1. Run `./scripts/bootstrap`. It installs mise if it is missing, trusts `mise.toml`, runs `mise install` (which links `.workbench`) and `mise run setup`, and finishes with `workbench project doctor`. Run without a terminal, it never edits the human's shell startup files.
2. Read what `workbench project doctor` reported. If `agent-shell-path` failed, ask the human before running `./scripts/bootstrap --configure-shell`, or show them the lines its fix gives. If `gh-auth` warned, walk them through `gh auth login`. `mise run doctor` checks again.
3. Stay in this session: read `.workbench/rules/workbench.md` now and follow it, reading each skill it names from `.workbench/skills/<name>/SKILL.md`. Orient with `workbench workflow status`, or `mise exec -- workbench workflow status` while `workbench` is not on this shell's `PATH`.
4. Tell the human that `/reload-plugins` in Claude Code or Oh My Pi (`/restart` in Oh My Pi if that is not enough) loads Workbench's skills and contract without losing this conversation, and that in other harnesses a new session does.

Harnesses without a Workbench plugin declaration, such as Codex, Cursor, or GitHub Copilot, do not load Workbench themselves: read `.workbench/rules/workbench.md` and the skills in `.workbench/skills/` directly.

## Purpose and layout

`hangar` runs the GitHub Actions jobs of Mark's private repositories on Mark's own machines, starting with tangerine, an always-on Ubuntu x64 host on Mark's tailnet; [`VISION.md`](VISION.md) says why. It is an agent-first command-line tool and a service: an unfamiliar agent discovers, inspects, previews, runs and verifies every operation from the installed binary.

Nothing is implemented yet: [proposal 0001](proposals/) defines the first version. `.agents/skills/designing-agent-first-clis` is the CLI contract; read it before designing or changing a command.

## Commands

Only the task interface (`mise run setup`, `check`, `fmt`, `status`, `validate`) exists so far.

## Platform rules and preview

- Never enroll or serve a public repository: a self-hosted runner on a public repository runs any fork's pull request on Mark's hardware.
- Never put a GitHub credential in a command argument, a plan, a log line or a result.
- License only once public. While the repository is private it carries no license: no `LICENSE` file and no license metadata. The change that makes it public copies `.agents/templates/LICENSE` to `LICENSE` with the year in its copyright line, adds MIT to whatever package metadata the release flow reads, and adds a `## License` section to `README.md` reading `MIT. See [LICENSE](LICENSE).` The License job in `.github/workflows/workbench.yml` fails a pull request that gets either side wrong. Never use another license.
