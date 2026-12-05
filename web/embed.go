// Package web embeds the built frontend (web/dist) into the desktop binary.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var assets embed.FS

// Dist returns the built frontend with dist/ as its root.
func Dist() fs.FS {
	sub, err := fs.Sub(assets, "dist")
	if err != nil {
		// fs.Sub only fails on an invalid path; "dist" is a constant.
		panic(err)
	}
	return sub
}
