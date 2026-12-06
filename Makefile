# SPDX-License-Identifier: MIT
GO ?= go
OUTPUT_DIR ?= .local/runtime
BUILD_FLAGS = -trimpath -ldflags=-s\ -w

.PHONY: build windows test vet notices release release-windows
build:
	mkdir -p $(OUTPUT_DIR)
	CGO_ENABLED=0 $(GO) build $(BUILD_FLAGS) -o $(OUTPUT_DIR)/media-rtc .

windows:
	mkdir -p $(OUTPUT_DIR)
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 $(GO) build $(BUILD_FLAGS) -o $(OUTPUT_DIR)/media-rtc.exe .

test:
	$(GO) test -race -count=1 ./...

vet:
	$(GO) vet ./...

notices:
	$(GO) run ./cmd/notices -out licenses

release:
	$(GO) run ./cmd/release

release-windows:
	$(GO) run ./cmd/release -goos windows -goarch amd64
