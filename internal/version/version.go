package version

import "fmt"

// Build metadata injected via -ldflags at compile time.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

// String formats build metadata for CLI output and health endpoints.
func String() string {
	return fmt.Sprintf("%s (commit %s, built %s)", Version, Commit, Date)
}
