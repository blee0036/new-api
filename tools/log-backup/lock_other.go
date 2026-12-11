//go:build !(linux || darwin || freebsd)

package main

// lockFile does nothing where flock is unavailable; the tool targets Linux.
func lockFile(string) (func(), error) {
	return func() {}, nil
}
