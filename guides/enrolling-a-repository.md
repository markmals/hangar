---
id: guide.enrolling-a-repository
title: Enrolling a Repository
---

# Enrolling a Repository

## What it does

Enrolling a private repository moves its Linux jobs from GitHub's hosted runners onto a hangar host such as tangerine. Each job runs in a fresh container that is removed when the job ends, so nothing one job leaves behind is visible to the next.

Enrollment does two things on GitHub. It registers a runner scale set named after the host's pool (`tangerine`) on the repository, and it sets the repository variable `LINUX_RUNNER` to that name. A workflow job reaches the pool by reading the variable in `runs-on`, with GitHub's own label as the default:

```yaml
jobs:
    check:
        runs-on: ${{ vars.LINUX_RUNNER || 'ubuntu-latest' }}
```

While the variable is set, that job runs on tangerine. When it is unset, because the repository was taken out or was never enrolled, the same workflow runs on `ubuntu-latest` as before. Jobs that name `ubuntu-latest` directly never move.

The exact contract of every command below, including each error, is in the [command reference](../docs/cli.md), and `hangar schema <command>` prints it from the installed binary. Hangar refuses public repositories: see [Private Repositories Only](../policies/0001-private-repositories-only.md).

## How to use it

You need the `hangar` command and a host it can reach: either run these on the host itself, or record the host first as [Setting Up a Host](setting-up-a-host.md) describes. Every command prints JSON; add `--output text` to read it yourself. With more than one host recorded, name one with `--host` (or `HANGAR_HOST`) for anything that changes something.

1. Find out whether the repository's workflows read the variable:

   ```sh
   hangar repos get markmals/ref
   ```

   `workflows.usage` is `reads-variable` when at least one workflow reads `LINUX_RUNNER`, `hardcoded` when the workflows name `ubuntu-latest` (or another `ubuntu-` label) directly, and `none` otherwise. `workflows.files` lists the files involved. A repository whose workflows do not read the variable can be enrolled, but nothing moves until a workflow is changed as shown above.

2. Preview the enrollment. A dry run checks everything against GitHub's current state and changes nothing:

   ```sh
   hangar repos enable markmals/ref --host tangerine --dry-run
   ```

   `changes` lists what a real run would do: create (or adopt) the scale set, open its session, and set the variable.

3. Enroll:

   ```sh
   hangar repos enable markmals/ref --host tangerine
   ```

   The receipt's `outcome` is `enabled`, or `already-enabled` when the repository was enrolled before; `scaleSet.id` is the scale set GitHub created. `caveats` warns when no workflow reads the variable yet.

4. Verify. Read the repository back, then push to a pull request and watch the job:

   ```sh
   hangar repos get markmals/ref
   hangar jobs list
   ```

   `enrollment` is `enabled`. While the job runs, `jobs list` shows it as `running` with its runner (`tangerine-…`) and container; on GitHub, the job's log names the same runner. Afterwards it shows `finished` with GitHub's result.

5. Take the repository out when you want its jobs back on GitHub's runners:

   ```sh
   hangar repos disable markmals/ref --host tangerine --wait
   ```

   The variable is removed first, so new runs go to GitHub at once. Jobs already assigned to tangerine finish there; then the scale set is deleted and the outcome is `disabled`. Without `--wait`, the outcome is `draining` until those jobs finish; `hangar repos get` shows the state.

## Worked example

```sh
hangar repos enable markmals/ref --host tangerine
```

```json
{
    "host": "tangerine",
    "target": "markmals/ref",
    "dryRun": false,
    "outcome": "enabled",
    "scaleSet": { "id": 41, "name": "tangerine" },
    "variable": { "name": "LINUX_RUNNER", "value": "tangerine" },
    "changes": [
        {
            "action": "create-scale-set",
            "detail": "create scale set \"tangerine\" on markmals/ref"
        },
        { "action": "open-session", "detail": "open the scale set's message session" },
        {
            "action": "set-variable",
            "detail": "set LINUX_RUNNER=tangerine; .github/workflows/ci.yml reads it"
        }
    ],
    "caveats": [],
    "actor": { "type": "ssh-key", "name": "mark-mac" }
}
```

The next push to a pull request on markmals/ref runs its `Check` job on tangerine.

## Limits and edge cases

- **Public, internal or archived repositories** are refused with `PRECONDITION_FAILED` (exit 3) and nothing changes; `details.reason` says which. A repository the GitHub App cannot see is `NOT_FOUND`. If an enrolled repository is made public, the service notices before its next job starts, takes it out at once, gives the job no runner, and reports it in `hangar service status`.
- **A variable set to another value** is a `CONFLICT` (exit 4): hangar never overwrites a value it did not set. Delete or change the variable in the repository's settings first, or leave the repository out. Taking a repository out likewise leaves a variable alone unless it holds the pool's name.
- **Repeating** `enable` or `disable` reports the current state and changes nothing.
- **Capacity.** Tangerine runs at most two jobs at once across every enrolled repository, each limited to 6 GiB of memory, 10 CPUs and 4,096 processes, and stopped after 6 hours. Further jobs wait in GitHub's queue until a slot frees.
- **What a job can reach.** Jobs reach the internet, including GitHub's cache service, but not the LAN, the tailnet or tangerine's own services. They resolve names through public DNS (Cloudflare's 1.1.1.1 and Quad9's 9.9.9.9), so LAN and tailnet names do not resolve inside a job. There is no Docker inside a job: workflows that use `services:`, `container:` or `docker` need GitHub's runners.
- **The service stopping.** Jobs already queued for tangerine wait for it to come back, up to GitHub's 24-hour queue limit. To send a repository's jobs back to GitHub while the service is down, delete the `LINUX_RUNNER` variable in the repository's settings.
- **Timeouts.** `--wait` gives up after `--timeout` (10 minutes by default) with `TIMEOUT`, exit 5, and the last known state in `details.repository`. The drain continues; run `hangar repos get` later.
