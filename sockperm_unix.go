//go:build !windows

package main

import "syscall"

// withOwnerOnlyUmask runs fn with a umask that makes anything it creates
// owner-only, then restores the previous umask.
//
// net.Listen gives no way to set the permissions of the socket it creates, so the
// usual chmod-afterwards leaves a window where the socket is connectable by other
// local users. ~/.config/zcoms is 0755, so that window is real rather than
// theoretical. Setting the umask closes it: the socket is never visible with
// looser permissions than 0600.
//
// The umask is process-global, so this must only be called during single-threaded
// startup, never once request goroutines are running.
func withOwnerOnlyUmask(fn func() error) error {
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	return fn()
}
