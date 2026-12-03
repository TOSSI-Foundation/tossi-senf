# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

VERSION ?= dev
IMAGE   ?= tossi/senf:$(VERSION)
# the version and build on the "TossiCore SENF starting" line (Tossi-libs util/logger), as every TossiCore NF
BUILD   ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
TOSSI_LDFLAGS ?= -X github.com/TOSSI-Foundation/Tossi-libs/util/logger.version=$(VERSION) \
	-X github.com/TOSSI-Foundation/Tossi-libs/util/logger.build=$(BUILD)
ORACLE  ?= $(HOME)/.local/nwdaf/venvs/senf-oracle/bin/python

.PHONY: all build lib tools test lint image clean testdata

all: build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w $(TOSSI_LDFLAGS)" -o bin/senf ./cmd/senf

# the sensing library the OCUDU gNB (branch sensing) loads: bin/libsenf_sensing.so
lib:
	CGO_ENABLED=1 go build -trimpath -buildmode=c-shared -ldflags "$(TOSSI_LDFLAGS)" -o bin/libsenf_sensing.so ./cmd/ocudu-sensing
	rm -f bin/libsenf_sensing.h

# the test tools (static, they also run in Alpine containers): af, fakegnb, sensagent, radareval, simeval
tools:
	CGO_ENABLED=0 go build -trimpath -o bin/ ./tools/...

test:
	go test -race ./...

lint:
	golangci-lint run ./...

# Regenerate the oracle vectors in testdata/ (needs the oracle venv, see docs).
testdata:
	for f in tools/oracle/*.py; do $(ORACLE) -I $$f || exit 1; done

# Tossi-libs is the sibling repo ../tossi-libs (go.mod), given to the build as the context "tossilibs"
image:
	docker build --build-context tossilibs=../tossi-libs --build-arg VERSION=$(VERSION) \
		--build-arg TOSSI_LDFLAGS="$(TOSSI_LDFLAGS)" -t $(IMAGE) .

clean:
	rm -rf bin
