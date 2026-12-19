.PHONY: fmt vet test build

fmt:
	gofmt -w .

vet:
	go vet ./internal/...

test:
	CGO_ENABLED=0 go test ./internal/...

build:
	go build -buildmode=c-shared -trimpath -ldflags="-s -w" -o out/cloudbase-oauth.dll ./cmd/cloudbase-plugin
