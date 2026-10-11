build:
    go build ./...

test:
    go test ./...

vet:
    go vet ./...

fmt:
    gofmt -l .
