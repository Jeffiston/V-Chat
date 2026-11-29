//go:build !windows

package winfocus

// Supported reports whether Show can find and raise windows on this OS.
const Supported = false

// Show is not implemented on this OS; it reports false.
func Show() bool { return false }
