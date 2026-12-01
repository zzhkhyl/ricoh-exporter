// Package version holds build-time metadata injected via -ldflags.
package version

var (
	// Version is the release version, e.g. v0.1.0.
	Version = "dev"
	// Commit is the git commit hash the binary was built from.
	Commit = "none"
	// Date is the build date in RFC3339 format.
	Date = "unknown"
)
