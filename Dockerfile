# syntax=docker/dockerfile:1

# 1. Static site (Hugo) + skill archive.
FROM hugomods/hugo:std-0.163.3 AS site
USER root
RUN apk add --no-cache zip
WORKDIR /src
COPY . .
RUN sh scripts/build-site.sh real \
 && if [ -d skill/kvaps ]; then \
      (cd skill && zip -qr -X ../site/public/kvaps-skill.zip kvaps); \
    else echo "skill/kvaps missing, no kvaps-skill.zip"; fi

# 2. Go binary with the site embedded.
FROM golang:1.26.10-alpine3.23 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY site/site.go ./site/site.go
COPY --from=site /src/site/public ./site/public
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/kaas-site ./cmd/kaas-site

# 3. Runtime.
FROM gcr.io/distroless/static:nonroot
COPY --from=build /out/kaas-site /kaas-site
COPY persona/chat-system.md /persona/chat-system.md
ENV ADDR=:8080 \
    PERSONA_FILE=/persona/chat-system.md \
    SHARE_DIR=/data
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/kaas-site"]
