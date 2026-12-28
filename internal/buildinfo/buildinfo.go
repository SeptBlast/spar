// Package buildinfo holds the release version and source repository, set at
// link time:
//
//	-ldflags "-X github.com/SeptBlast/spar/internal/buildinfo.Version=1.2.3
//	          -X github.com/SeptBlast/spar/internal/buildinfo.Repo=owner/name"
package buildinfo

// Version is the semantic version of this build without the leading "v",
// or "dev" for a local build.
var Version = "dev"

// Repo is the GitHub repository (owner/name) whose releases update checks
// look at.
var Repo = "SeptBlast/spar"
