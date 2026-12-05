// Package version holds the NimCode release identifier.
package version

import "strings"

// These values are overridden at release time with
// -ldflags "-X github.com/nimcode/nimcode/internal/version.Version=...".
var (
	Version = "3.2.0-dev"
	Commit  = ""
	Date    = ""
)

// Info renders the version with build metadata when available.
func Info() string {
	s := "NimCode " + Version
	var extra []string
	if Commit != "" {
		extra = append(extra, "commit "+Commit)
	}
	if Date != "" {
		extra = append(extra, "built "+Date)
	}
	if len(extra) > 0 {
		s += " (" + strings.Join(extra, ", ") + ")"
	}
	return s
}
