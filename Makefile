BINARY := dockertui
BIN_DIR := bin

.PHONY: build test test-race vet fmt lint tidy clean install

build:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build -trimpath -o $(BIN_DIR)/$(BINARY) .

test:
	go test -v ./...

test-race:
	go test -race ./...

vet:
	go vet ./...

fmt:
	gofmt -s -w .

fmt-check:
	@test -z "$$(gofmt -l .)" || (echo "Unformatted files:"; gofmt -l .; exit 1)

lint:
	golangci-lint run ./...

tidy:
	go mod tidy

install:
	CGO_ENABLED=0 go install -trimpath .

clean:
	rm -rf $(BIN_DIR)
