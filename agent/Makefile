# foxsync agent. Requires Go (https://go.dev/dl/); no cgo.
export CGO_ENABLED = 0
VERSION ?= 0.2.0-dev
COMMIT ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
# MIN_FLOOR: the release's min_version, compiled in as the floor no roll back may go below (release.sh sets it)
MIN_FLOOR ?=
LDFLAGS = -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X foxsync/internal/release.compiledFloor=$(MIN_FLOOR)

.PHONY: all policy ui build test vet cross check-windows clean

all: policy vet test build

# Single source of truth is ../policy/default.json; the embedded copy is generated, never edited.
policy:
	go generate ./internal/policy

# Builds the GUI (needs node) and refreshes the committed copy that is embedded in the agent, plus
# the hashes that TestEmbeddedUIIsFresh checks. `go build` itself never needs node.
ui:
	cd ../ui && npm ci && npm run build
	rm -rf internal/uiassets/dist
	cp -r ../ui/dist internal/uiassets/dist
	go run ./cmd/uihash ../ui internal/uiassets/dist internal/uiassets

build: policy
	go build -trimpath -ldflags '$(LDFLAGS)' -o bin/foxsync ./cmd/foxsync

vet:
	go vet ./...

test:
	go test ./...

cross: policy
	GOOS=linux GOARCH=amd64 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/foxsync-linux-amd64 ./cmd/foxsync
	GOOS=linux GOARCH=arm64 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/foxsync-linux-arm64 ./cmd/foxsync
	GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/foxsync-linux-armv7 ./cmd/foxsync
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/foxsync-windows-amd64.exe ./cmd/foxsync
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags '$(LDFLAGS) -H=windowsgui' -o bin/foxsyncw-windows-amd64.exe ./cmd/foxsync

# Windows must keep compiling and vetting (DESIGN section 52); also run by the e2e suite.
check-windows:
	bash scripts/check-windows-build.sh

clean:
	rm -rf bin
