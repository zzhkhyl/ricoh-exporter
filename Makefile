BINARY  := ricoh-exporter
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
MODULE  := github.com/zzhkhyl/ricoh-exporter
LDFLAGS := -s -w \
	-X $(MODULE)/internal/version.Version=$(VERSION) \
	-X $(MODULE)/internal/version.Commit=$(COMMIT) \
	-X $(MODULE)/internal/version.Date=$(DATE)

.PHONY: all build test vet fmt run docker integration clean

all: vet test build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/ricoh-exporter

test:
	go test ./...

integration:
	@test -n "$(RICOH_TARGET)" || (echo "RICOH_TARGET is required" && exit 1)
	go test -tags=integration ./internal/ricoh -v -run TestIntegration

vet:
	go vet ./...

fmt:
	gofmt -l -w .

run: build
	./bin/$(BINARY) --config.file config.example.yaml --log.level debug

docker:
	docker build -f deploy/Dockerfile \
		--build-arg VERSION=$(VERSION) \
		--build-arg COMMIT=$(COMMIT) \
		--build-arg DATE=$(DATE) \
		-t ricoh-exporter:$(VERSION) .

clean:
	rm -rf bin
