# The runner image hangar's docker engine starts every job from. `hangar image build`, and the
# service once a day, build it for the latest actions/runner release; RUNNER_VERSION pins the base.
# It adds what Mark's private repositories' Linux jobs need beyond jdx/mise-action, as GitHub's
# hosted images have them. `hangar host check` runs its firewall probe in this image with python3.
ARG RUNNER_VERSION
FROM ghcr.io/actions/actions-runner:${RUNNER_VERSION}

USER root
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        build-essential \
        ca-certificates \
        curl \
        git \
        jq \
        libssl-dev \
        openssh-client \
        pkg-config \
        python3 \
        sudo \
        unzip \
        zstd \
    && rm -rf /var/lib/apt/lists/*
# The GitHub CLI from its own apt repository, as GitHub's hosted images carry it, for jobs that
# call `gh` (pull request comments, API calls) with the job's token.
RUN install -d -m 0755 /etc/apt/keyrings \
    && curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg -o /etc/apt/keyrings/githubcli-archive-keyring.gpg \
    && chmod go+r /etc/apt/keyrings/githubcli-archive-keyring.gpg \
    && echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" > /etc/apt/sources.list.d/github-cli.list \
    && apt-get update \
    && apt-get install -y --no-install-recommends gh \
    && rm -rf /var/lib/apt/lists/*
# Chromium's libraries and fonts, as `playwright install --with-deps chromium` installs them on
# Ubuntu 24.04, for jobs that test in a browser.
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        fonts-freefont-ttf \
        fonts-ipafont-gothic \
        fonts-liberation \
        fonts-noto-color-emoji \
        fonts-tlwg-loma-otf \
        fonts-unifont \
        fonts-wqy-zenhei \
        libasound2t64 \
        libatk-bridge2.0-0t64 \
        libatk1.0-0t64 \
        libatspi2.0-0t64 \
        libcairo2 \
        libcups2t64 \
        libdbus-1-3 \
        libdrm2 \
        libfontconfig1 \
        libfreetype6 \
        libgbm1 \
        libglib2.0-0t64 \
        libnspr4 \
        libnss3 \
        libpango-1.0-0 \
        libx11-6 \
        libxcb1 \
        libxcomposite1 \
        libxdamage1 \
        libxext6 \
        libxfixes3 \
        libxkbcommon0 \
        libxrandr2 \
        xfonts-cyrillic \
        xfonts-scalable \
        xvfb \
    && rm -rf /var/lib/apt/lists/*
# Passwordless sudo inside the container, as on GitHub's hosted runners.
RUN echo 'runner ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/runner && chmod 0440 /etc/sudoers.d/runner

USER runner
WORKDIR /home/runner
