VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/Jeffiston/V-Chat/internal/core.Version=$(VERSION)
PKG     := ./cmd/vchat

.PHONY: build run test vet winres windows sign linux mac dist clean

## build: build for the current OS into dist/
build:
	go build -ldflags "$(LDFLAGS)" -o dist/vchat$(if $(filter windows,$(shell go env GOOS)),.exe,) $(PKG)

## run: build and run with a throw-away data directory
run: build
	./dist/vchat --data ./dist/dev-data

## test: run all tests with the race detector
test:
	go test -race ./...

vet:
	go vet ./...

## winres: generate Windows resources (icon, version info, manifest)
winres:
	go generate ./cmd/vchat

## windows: Windows 64-bit GUI build (no console window)
windows: winres
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -ldflags "$(LDFLAGS) -H=windowsgui" -o dist/vchat-windows-amd64.exe $(PKG)

## sign: sign the Windows build for network updates (make sign VERSION=0.4.0 KEY=path/to/key)
sign:
	go run ./cmd/vchat-release sign -key $(KEY) -version $(VERSION) -platform windows-amd64 dist/vchat-windows-amd64.exe

## linux: Linux 64-bit build
linux:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o dist/vchat-linux-amd64 $(PKG)

## mac: macOS build (run on a Mac; the tray icon needs cgo)
mac:
	CGO_ENABLED=1 go build -ldflags "$(LDFLAGS)" -o dist/vchat-macos-$(shell go env GOARCH) $(PKG)

## dist: cross-compile Windows and Linux binaries
dist: windows linux

clean:
	rm -rf dist
