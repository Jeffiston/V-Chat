//go:build !windows && !darwin && !linux && !freebsd && !openbsd && !netbsd

package autostart

const supported = false

func enabled() bool        { return false }
func enable(e Entry) error { return nil }
func disable() error       { return nil }
