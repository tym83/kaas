SKILL_DIR := ../skill/kvaps
ASSETS    := internal/persona/assets

.PHONY: sync build test lint check

# Copy skill/kvaps into the embedded assets. Go embed cannot reach parent
# directories, so the module keeps a synced copy; TestAssetsInSync fails when
# it drifts.
sync:
	rsync -a --delete $(SKILL_DIR)/ $(ASSETS)/

build:
	go build ./...

test:
	go test ./...

lint:
	golangci-lint run

check: build test lint
