.PHONY: run build test
run:
	go run ./cmd/handtune
build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$$(git describe --tags --always 2>/dev/null || echo dev)" -o handtune ./cmd/handtune
test:
	go vet ./... && go test -race ./...
