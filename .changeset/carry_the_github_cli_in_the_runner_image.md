---
default: patch
---

# Carry the GitHub CLI in the runner image

The runner image now includes `gh` from the GitHub CLI's apt repository, as GitHub's ubuntu-latest image does, so jobs that comment on pull requests or call the API with `gh` run on a hangar host unchanged.
