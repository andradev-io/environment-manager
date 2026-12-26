# Shell lab: envmgr built from this checkout next to many shells.
# Build context: the repository root (run.sh does that). linux/amd64 only.
#
# Base images are pinned by the digest of their linux/amd64 manifest, release
# downloads by version and SHA-256. Distro packages come from the pinned
# Debian release and follow its updates.

# golang:1.26-trixie (1.26.12)
FROM docker.io/library/golang@sha256:f428f2b6fd3eba673d716c52be465c3881127a51c1b4ebe3d6e21dc19a27530d AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
# Only the Go sources, so that editing a test file does not rebuild envmgr.
COPY main.go ./
COPY commands/ commands/
COPY constants/ constants/
COPY helpers/ helpers/
COPY integrations/ integrations/
COPY internal/ internal/
COPY services/ services/
COPY types/ types/
COPY utils/ utils/
RUN CGO_ENABLED=0 go build -buildvcs=false -trimpath \
    -ldflags "-X github.com/andradev-io/environment-manager/internal/buildinfo.Version=shelllab" \
    -o /out/envmgr main.go

# debian:trixie (trixie-20261123), the pin of scripts/ci/packages/images.sh
FROM docker.io/library/debian@sha256:1c2fd3096624441883bc13fd646c376664b3ee8a990fde0f6246e567349512e9 AS releases
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl gcc libc6-dev libncurses-dev make \
    && rm -rf /var/lib/apt/lists/*
ARG PWSH_VERSION=7.7.1
ARG PWSH_SHA256=a65a8c81e51dbc4d4f492c737b0a0c635444107748bfb470b04819932dde79eb
ARG NU_VERSION=0.118.0
ARG NU_SHA256=914a5c3ba77a5c9395400247fd132de523b94026c16ff26921434a7ecd67c010
ARG YASH_VERSION=2.62
ARG YASH_SHA256=4ee4871dd041fe73e269351d68c1fccecfc892d99ef125473c30335f6df0d3ee
WORKDIR /dl
RUN test "$(dpkg --print-architecture)" = amd64 \
    && curl -fsSL -o pwsh.tar.gz "https://github.com/PowerShell/PowerShell/releases/download/v${PWSH_VERSION}/powershell-${PWSH_VERSION}-linux-x64.tar.gz" \
    && curl -fsSL -o nu.tar.gz "https://github.com/nushell/nushell/releases/download/${NU_VERSION}/nu-${NU_VERSION}-x86_64-unknown-linux-gnu.tar.gz" \
    && curl -fsSL -o yash.tar.gz "https://github.com/magicant/yash/releases/download/${YASH_VERSION}/yash-${YASH_VERSION}.tar.gz" \
    && printf '%s  %s\n' "$PWSH_SHA256" pwsh.tar.gz "$NU_SHA256" nu.tar.gz "$YASH_SHA256" yash.tar.gz | sha256sum -c - \
    && mkdir -p /opt/pwsh /opt/nu /opt/yash/bin \
    && tar -xzf pwsh.tar.gz -C /opt/pwsh && chmod 0755 /opt/pwsh/pwsh \
    && tar -xzf nu.tar.gz --strip-components=1 -C /opt/nu \
    && tar -xzf yash.tar.gz \
    && cd "yash-${YASH_VERSION}" && ./configure --prefix=/opt/yash && make -j"$(nproc)" && cp yash /opt/yash/bin/

FROM docker.io/library/debian@sha256:1c2fd3096624441883bc13fd646c376664b3ee8a990fde0f6246e567349512e9
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
       bash busybox ca-certificates csh dash elvish fish ksh93u+m less libicu76 libncursesw6 libssl3t64 \
       mksh nano posh procps rc tcsh tmux xonsh zsh \
    && rm -rf /var/lib/apt/lists/*
COPY --from=releases /opt/pwsh/ /opt/pwsh/
COPY --from=releases /opt/yash/ /opt/yash/
COPY --from=releases /opt/nu/nu /usr/local/bin/nu
RUN ln -s /opt/pwsh/pwsh /usr/local/bin/pwsh \
    && ln -s /opt/yash/bin/yash /usr/local/bin/yash \
    && useradd --create-home --uid 1000 --shell /bin/bash lab \
    && install -d -o lab -g lab /results
COPY --from=build /out/envmgr /usr/local/bin/envmgr
COPY lab/shells/ /opt/lab/
RUN rm -rf /opt/lab/results && chmod 0755 /opt/lab/*.sh /opt/lab/bin/*
ENV PATH=/opt/lab/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    LANG=C.UTF-8 \
    LC_ALL=C.UTF-8 \
    POWERSHELL_TELEMETRY_OPTOUT=1 \
    POWERSHELL_UPDATECHECK=Off \
    DOTNET_CLI_TELEMETRY_OPTOUT=1
USER lab
WORKDIR /home/lab
CMD ["/opt/lab/parallel.sh"]
