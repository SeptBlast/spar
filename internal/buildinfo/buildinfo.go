// Package buildinfo holds the release version, set at link time:
//
//	-ldflags "-X github.com/SeptBlast/spar/internal/buildinfo.Version=1.2.3"
package buildinfo

// Version is the semantic version of this build without the leading "v",
// or "dev" for a local build.
var Version = "dev"
