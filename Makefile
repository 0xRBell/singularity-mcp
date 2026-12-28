.PHONY: dev dev-go dev-web build build-web build-go test vet clean

BINARY := bin/singularity-mcp

build: build-web build-go

build-web:
	pnpm --dir web install --frozen-lockfile || pnpm --dir web install
	pnpm --dir web build

build-go:
	mkdir -p bin
	go build -o $(BINARY) ./cmd/singularity-mcp

dev:
	@trap 'kill 0' INT TERM EXIT; \
	air -c .air.toml & \
	pnpm --dir web dev & \
	wait

dev-go:
	air -c .air.toml

dev-web:
	pnpm --dir web dev

test:
	go test -race ./...

vet:
	go vet ./...

clean:
	rm -rf bin tmp web/dist
