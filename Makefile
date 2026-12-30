# Makefile builds, tests, and runs teletui as a single static Go binary.

BINARY := teletui
PKG := ./cmd/teletui

.PHONY: build run test vet clean

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o $(BINARY) $(PKG)

run: build
	./$(BINARY)

test:
	go test ./...

vet:
	go vet ./...

clean:
	rm -f $(BINARY)
