//go:build windows

package cli

// processAlive cannot tell on Windows, so the holder of a lock an older
// release left counts as alive and --force stays the way out of it. bam's own
// locks need no such guess: Windows drops them when their process ends.
func processAlive(int) bool { return true }
