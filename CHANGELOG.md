## 0.0.1 (2026-12-18)

### Features

#### Run private repositories' Linux jobs on your own machines

hangar's first version. A service on a Linux host with Docker (tangerine) runs the Linux jobs of enrolled private repositories in single-use containers through GitHub's runner scale sets: at most the pool's slots at once, each job with its own memory, CPU and process limits, on a network that reaches the internet but not the LAN, the tailnet or the host. The agent-first `hangar` command enrolls a repository (`repos enable`), takes it out (`repos disable`), and shows repositories, jobs and the service's health, on the host or from a Mac over the service's own SSH server. Public repositories are always refused. See guides/setting-up-a-host.md and guides/enrolling-a-repository.md.

### Fixes

#### Run browser tests in the runner image

The runner image now carries Chromium's libraries and fonts, as `playwright install --with-deps chromium` installs them on Ubuntu 24.04, so jobs that test with Playwright's Chromium run on a hangar host as they do on GitHub's ubuntu-latest.
