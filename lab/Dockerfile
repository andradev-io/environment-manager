# Images of the test lab (compose.yaml), built from this checkout. Targets: server, user, proxy.
FROM docker.io/library/node:22-bookworm-slim AS panel
WORKDIR /panel
COPY panel/package.json panel/package-lock.json ./
RUN npm ci
COPY panel/ ./
RUN npm run build

FROM docker.io/library/golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN rm -rf internal/web/dist
COPY --from=panel /panel/dist/ internal/web/dist/
RUN CGO_ENABLED=0 go build -buildvcs=false -trimpath \
    -ldflags "-X github.com/andradev-io/environment-manager/internal/buildinfo.Version=lab" \
    -o /out/envmgr main.go

# TLS in front of the config server (envmgr refuses plain http outside localhost).
FROM docker.io/library/caddy:2-alpine AS proxy
COPY lab/Caddyfile /etc/caddy/Caddyfile

FROM docker.io/library/debian:trixie-slim AS server
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl expect jq oathtool openssl procps qrencode \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/envmgr /usr/local/bin/envmgr
COPY lab/server/ /usr/local/bin/
COPY lab/demo-config/ /usr/local/share/lab/demo-config/
RUN chmod 0755 /usr/local/bin/lab-*
ENV ENVMGR_HOME=/data
ENTRYPOINT ["/usr/local/bin/lab-server"]

FROM docker.io/library/debian:trixie-slim AS user
# The apt lists stay: "envmgr packages install" asks apt about them.
RUN apt-get update \
    && apt-get install -y --no-install-recommends bash ca-certificates curl dbus fish git gnome-keyring gnupg \
       less nano openssh-client procps sudo zsh
# gopass for the secrets features: the pinned release, checksum verified (not Debian's unrelated "gopass").
COPY scripts/ci/install-gopass.sh /tmp/install-gopass.sh
RUN if [ "$(uname -m)" = x86_64 ]; then bash /tmp/install-gopass.sh /usr/local/bin; else echo "no pinned gopass for this CPU"; fi \
    && mkdir -p /usr/local/share/lab && mv /tmp/install-gopass.sh /usr/local/share/lab/
COPY --from=build /out/envmgr /usr/local/bin/envmgr
COPY lab/user/ /usr/local/bin/
COPY lab/samples/ /usr/local/share/lab/samples/
RUN chmod 0755 /usr/local/bin/lab-* \
    && useradd --create-home --shell /bin/bash dev \
    && echo "dev ALL=(ALL) NOPASSWD:ALL" > /etc/sudoers.d/dev
USER dev
WORKDIR /home/dev
ENV ENVMGR_CONFIG_URL=https://config.lab.test \
    ENVMGR_HOSTS_FILE=/home/dev/lab/hosts \
    DBUS_SESSION_BUS_ADDRESS=unix:path=/tmp/lab-dbus \
    SHELL=/bin/bash \
    LANG=C.UTF-8
ENTRYPOINT ["/usr/local/bin/lab-user"]
