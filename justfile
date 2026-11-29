build:
    go build ./...

cli:
    go build -o bin/goasic ./cmd/goasic

test:
    go test ./...

vet:
    go vet ./...

fmt:
    gofmt -l .
