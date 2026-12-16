---
title: A Vision for Hangar
updated: 2026-12-16
---

# A Vision for Hangar

## Introduction

Hangar runs the GitHub Actions jobs of Mark's private repositories on machines Mark already owns, instead of on GitHub-hosted runners billed by the minute. It serves Mark's personal account and the organizations Mark owns, and the coding agents that work in those repositories.

GitHub bills hosted minutes on private repositories, macOS minutes at about ten times the Linux rate, and a personal account has no account-wide self-hosted runners: each repository needs its own registration. Registering, maintaining and cleaning up runners per repository by hand does not happen in practice. Hangar makes it one command: it registers each repository or organization with GitHub's runner scale set service, starts a fresh single-use runner for every job GitHub assigns, and gives agents a command-line interface they can discover and verify on their own.

## Goals

- Private repositories' jobs run on Mark's machines at no per-minute cost, and fall back to GitHub-hosted runners whenever hangar is not serving them.
- Enrolling a repository, new or existing, and taking it back out are single commands an agent can discover, preview, run and verify without a person.
- Every job starts on a clean runner, and nothing one job leaves behind is visible to the next.
- A runner machine stays a good neighbor on a shared host: it runs a bounded number of jobs, within bounded memory, and jobs cannot reach the home network.
- Adding a machine, such as a Mac for macOS jobs, is configuration and a provider, not a redesign.

## Minimum viable product

Tangerine (Ubuntu, x64, Docker) runs the Linux jobs of Mark's enrolled private repositories, personal and organization alike. An agent enrolls a repository with `hangar`, which registers it with GitHub and points the repository's Linux jobs at tangerine. A service on tangerine starts one container per job, never more at once than tangerine can afford, and removes it when the job ends. `hangar` reports what is enrolled, what is running and whether the service is healthy, and an agent finds and uses all of it from the installed binary alone.

## Design principles

- **Private repositories only** — Hangar refuses to serve a public repository. A self-hosted runner on a public repository runs any fork's pull request on Mark's hardware, and public repositories already get GitHub's hosted runners free.
- **The hosted runner stays the fallback** — Workflows name hangar's runner through a repository variable with GitHub's label as the default, so taking a repository out, or a machine going down, sends its jobs back to GitHub instead of leaving them queued.
- **GitHub schedules, hangar provisions** — GitHub's scale set service decides which job goes where. Hangar tells it how many runners a machine can start, and starts them. GitHub needs no inbound path: no webhooks, nothing exposed to the internet.
- **Agent-first** — Every operation follows the agent-first CLI contract in `.agents/skills/designing-agent-first-clis`: discovery commands, JSON results, structured errors, dry runs and read-back.
- **Clean runners before warm caches** — Speed comes after isolation. Any cache that outlives a job is an explicit, per-repository choice, and release jobs restore none.

## Beyond the minimum

- macOS jobs on a Mac, one virtual machine per job.
- Build caches that persist between a repository's CI jobs.
- Linux arm64 jobs in virtual machines on Apple silicon.
- Release and other credentialed jobs on Mark's machines, which today stay on GitHub-hosted runners.

## Non-goals

- Public repositories — the security reason above; hosted runners serve them free.
- Windows runners — Mark has no Windows machine, and Windows minutes cost about twice Linux, little enough to leave on GitHub.
- Other owners' repositories — hangar trusts one owner's code; isolating mutually untrusted tenants is a different product.
- Kubernetes or Actions Runner Controller — one or two machines do not need a cluster, and GitHub's scale set client gives the same scheduling without one.
- Replacing GitHub Actions — workflows, logs and the Actions interface stay GitHub's.

## Revision history

| Date       | Change                                                                    | Related proposal |
| ---------- | ------------------------------------------------------------------------- | ---------------- |
| 2026-12-16 | Created this vision.                                                      | N/A              |
| 2026-12-16 | GitHub needs no inbound path, rather than hangar opening no ports at all. | proposal.0001    |
