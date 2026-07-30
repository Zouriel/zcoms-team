//go:build windows

package main

// withOwnerOnlyUmask just runs fn on Windows. There is no umask; AF_UNIX socket
// files inherit the containing directory's ACL, and the explicit chmod the caller
// does afterwards is a no-op there too.
func withOwnerOnlyUmask(fn func() error) error { return fn() }
