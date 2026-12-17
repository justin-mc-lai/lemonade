SHELL := /bin/bash
GO ?= go
BUF ?= $(HOME)/go/bin/buf

.PHONY: proto test vet build verify

proto:
	$(BUF) lint
	$(BUF) generate

test:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

build:
	$(GO) build ./...

verify: test vet build
	@for dir in openspec/changes/*/; do \
		[ -f "$$dir/proposal.md" ] || continue; \
		name=$$(basename $$dir); \
		openspec validate $$name --strict || exit 1; \
	done
	python3 scripts/openspec_gate.py --repo .
