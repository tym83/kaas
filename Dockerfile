# syntax=docker/dockerfile:1

# 1. Static site (Hugo) + skill archive. The build is embedded into the
#    server as a fallback; the sources go into the runtime image so the pod
#    can rebuild the site with the agent's overlay.
FROM hugomods/hugo:std-0.163.3 AS site
USER root
RUN apk add --no-cache zip
WORKDIR /src
COPY . .
RUN if [ -d skill/kvaps ]; then \
      (cd skill && zip -qr -X ../site/static/kvaps-skill.zip kvaps); \
    else echo "skill/kvaps missing, no kvaps-skill.zip"; fi \
 && sh scripts/build-site.sh real \
 && mkdir -p /srv \
 && cp -R site /srv/site \
 && rm -rf /srv/site/public /srv/site/resources /srv/site/site.go /srv/site/.hugo_build.lock

# 2. The same Hugo release as a static binary for the runtime image.
FROM alpine:3.23 AS hugo
ARG TARGETARCH=amd64
ARG HUGO_VERSION=0.163.3
ARG HUGO_SHA256_amd64=ec422258f9a4ffc241de8707297e32311cd86fcc9b2813632617ff4d44935d91
ARG HUGO_SHA256_arm64=a4185cf0308ff3a61a2828563f70f476fcef30d02e9b00fb562eb1bd085195a5
RUN set -eu; \
    case "$TARGETARCH" in amd64) sum="$HUGO_SHA256_amd64" ;; arm64) sum="$HUGO_SHA256_arm64" ;; *) echo "unsupported $TARGETARCH"; exit 1 ;; esac; \
    f="hugo_${HUGO_VERSION}_linux-${TARGETARCH}.tar.gz"; \
    wget -q "https://github.com/gohugoio/hugo/releases/download/v${HUGO_VERSION}/$f"; \
    echo "$sum  $f" | sha256sum -c -; \
    tar -xzf "$f" hugo; \
    install -m 0755 hugo /usr/local/bin/hugo; \
    /usr/local/bin/hugo version

# 3. Go binaries; kaas-site embeds the site built in stage 1.
FROM golang:1.26.10-alpine3.23 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY site/site.go ./site/site.go
COPY --from=site /src/site/public ./site/public
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/kaas-site ./cmd/kaas-site \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/kaas-agent ./cmd/kaas-agent

# 4. Agent runtime (ghcr.io/tym83/kaas-agent, built with --target agent):
#    the kaas-agent binary, the site sources it reads, and what the Kimi Code
#    CLI needs. The CLI itself is installed at container start into the data
#    volume (/data/kimi/bin), where its login lives too.
FROM debian:bookworm-20261104-slim@sha256:734a72b3d6142a71993b4bc580ca01d8ca687f77a2c422d96a961d3376b179bc AS agent
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl tar gzip \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd -g 65532 nonroot \
 && useradd -u 65532 -g 65532 -d /data/kimi/home -M -s /bin/bash nonroot
COPY --from=build /out/kaas-agent /kaas-agent
COPY --from=site /srv/site /srv/site
COPY scripts/agent/kaas-agent-start scripts/agent/kimi-install scripts/agent/kimi-login /usr/local/bin/
ENV DATA_DIR=/data \
    SITE_SRC=/srv/site \
    KIMI_CODE_HOME=/data/kimi
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/kaas-agent-start"]

# 5. Site runtime (ghcr.io/tym83/kaas-site, the default target): both
#    binaries, hugo and the site sources.
FROM gcr.io/distroless/static:nonroot
COPY --from=build /out/kaas-site /kaas-site
COPY --from=build /out/kaas-agent /kaas-agent
COPY --from=hugo /usr/local/bin/hugo /usr/local/bin/hugo
COPY --from=site /srv/site /srv/site
COPY persona/chat-system.md /persona/chat-system.md
ENV ADDR=:8080 \
    PERSONA_FILE=/persona/chat-system.md \
    SHARE_DIR=/data \
    HUGO_BIN=/usr/local/bin/hugo
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/kaas-site"]
