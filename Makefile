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
	openspec validate core-protocol-and-edge-skeleton --strict
	python3 scripts/openspec_gate.py --repo .
