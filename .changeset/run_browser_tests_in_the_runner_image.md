---
default: patch
---

# Run browser tests in the runner image

The runner image now carries Chromium's libraries and fonts, as `playwright install --with-deps chromium` installs them on Ubuntu 24.04, so jobs that test with Playwright's Chromium run on a hangar host as they do on GitHub's ubuntu-latest.
