//go:build !unix

package cloud

import "os/exec"

// ownProcessGroup keeps exec's default: only the process itself is killed.
func ownProcessGroup(*exec.Cmd) {}
