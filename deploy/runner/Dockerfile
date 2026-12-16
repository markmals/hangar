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
# Passwordless sudo inside the container, as on GitHub's hosted runners.
RUN echo 'runner ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/runner && chmod 0440 /etc/sudoers.d/runner

USER runner
WORKDIR /home/runner
