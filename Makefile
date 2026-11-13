# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

VERSION ?= dev
IMAGE   ?= tossi/senf:$(VERSION)
ORACLE  ?= $(HOME)/.local/nwdaf/venvs/senf-oracle/bin/python

.PHONY: all build test lint image clean testdata

all: build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/senf ./cmd/senf

test:
	go test -race ./...

lint:
	golangci-lint run ./...

# Regenerate the oracle vectors in testdata/ (needs the oracle venv, see docs).
testdata:
	for f in tools/oracle/*.py; do $(ORACLE) -I $$f || exit 1; done

image:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE) .

clean:
	rm -rf bin
