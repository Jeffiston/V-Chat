package main

// Windows resources (icon, version info, DPI-aware manifest) are compiled
// into rsrc_windows_*.syso files, which "go build" links automatically for
// Windows targets. They are generated, not committed: run
//
//	go generate ./cmd/vchat
//
// before a Windows build (CI, "make windows" and the release workflow do
// this). Builds without them work; the .exe just has no icon.

//go:generate go run ../../internal/icon/genicon -png winres/icon.png -size 256 -ico winres/icon.ico
//go:generate go run github.com/tc-hib/go-winres@v0.3.3 simply --icon winres/icon.png --manifest gui --product-name V-Chat --file-description "V-Chat LAN messenger" --product-version 0.3.0 --file-version 0.3.0 --original-filename vchat.exe --copyright "V-Chat contributors" --arch amd64,arm64,386 --out rsrc
