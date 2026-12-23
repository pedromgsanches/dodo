# GNU Makefile for DoDo
BINARY  := dodo
PREFIX  ?= /usr/local
DESTDIR ?=
# -s -w drops the symbol table and DWARF debug info (no runtime cost);
# -trimpath removes build paths. Use `make build LDFLAGS=` for a debuggable binary.
LDFLAGS ?= -s -w

.DEFAULT_GOAL := build
.PHONY: build test vet fmt lint check install uninstall clean

build:
	go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) .

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w *.go

lint:
	golangci-lint run ./...

# everything that should pass before a commit
check: vet test lint
	@test -z "$$(gofmt -l .)" || { echo "gofmt needed:"; gofmt -l .; exit 1; }

install: build
	install -D -m 0755 $(BINARY) $(DESTDIR)$(PREFIX)/bin/$(BINARY)

uninstall:
	rm -f $(DESTDIR)$(PREFIX)/bin/$(BINARY)

clean:
	rm -f $(BINARY)
