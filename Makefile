# kvaps site: Hugo site + Go server (root module). The MCP server in mcp/ is
# a separate module with its own Makefile.

GOLANGCI_LINT ?= golangci-lint
SKILL_ZIP     := site/public/kvaps-skill.zip

.PHONY: all site site-fixtures skill-zip build test lint ogcard run manifests chart-persona chart-check

all: site build

## site: build site/public from site/content and site/data, plus the skill zip
site:
	scripts/build-site.sh real
	$(MAKE) skill-zip

## site-fixtures: build site/public from testdata/site (no real content needed)
site-fixtures:
	scripts/build-site.sh fixtures
	$(MAKE) skill-zip

## skill-zip: pack skill/kvaps into the built site (skipped when skill/ is absent)
skill-zip:
	@if [ -d skill/kvaps ]; then \
		rm -f $(SKILL_ZIP); \
		(cd skill && zip -qr -X ../$(SKILL_ZIP) kvaps) && echo "packed $(SKILL_ZIP)"; \
	else echo "skill/kvaps missing, skipping $(SKILL_ZIP)"; fi

## build: build the server binary with the embedded site
build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/kaas-site ./cmd/kaas-site

test:
	go test ./...

lint:
	$(GOLANGCI_LINT) run ./...

## ogcard: regenerate site/static/img/og-card.png
ogcard:
	go run ./cmd/ogcard

## run: serve locally (needs an OpenAI-compatible LLM at LLM_BASE_URL)
run: build
	SHARE_DIR=./data PERSONA_FILE=persona/chat-system.md ./bin/kaas-site

## manifests: render deploy/workshop with the persona ConfigMap
manifests:
	cp persona/chat-system.md deploy/workshop/chat-system.md
	kubectl kustomize deploy/workshop

## chart-persona: copy the persona into the Helm chart (Helm reads only files inside the chart)
chart-persona:
	cp persona/chat-system.md charts/kaas/files/chat-system.md

## chart-check: lint and render the Helm chart and the Cozystack catalog, validate with kubeconform
chart-check:
	scripts/chart-check.sh
