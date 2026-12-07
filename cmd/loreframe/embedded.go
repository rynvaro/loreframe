//go:build loreframe_embed

package main

import (
	"io/fs"

	bundledassets "github.com/rynvaro/loreframe/assets"
	bundledweb "github.com/rynvaro/loreframe/web"
)

func init() {
	bundledCatalog = bundledassets.Files
	// Go verifies the embedded dist directory at build time.
	var err error
	bundledWeb, err = fs.Sub(bundledweb.Files, "dist")
	if err != nil {
		panic(err)
	}
}
