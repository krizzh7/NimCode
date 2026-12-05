//go:build windows

package workspace

// deviceOf is unavailable on Windows; cross-device checks are skipped there.
func deviceOf(string) (uint64, bool) { return 0, false }
