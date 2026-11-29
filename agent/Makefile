# foxsync agent. Requires Go (https://go.dev/dl/); no cgo.
export CGO_ENABLED = 0
VERSION ?= 0.2.0-dev
LDFLAGS = -s -w -X main.version=$(VERSION)

.PHONY: all policy build test vet cross clean

all: policy vet test build

# Single source of truth is ../policy/default.json; the embedded copy is generated, never edited.
policy:
	go generate ./internal/policy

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

clean:
	rm -rf bin
