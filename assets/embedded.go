//go:build loreframe_embed

package bundledassets

import "embed"

// Files is the read-only catalog and trusted bundled SVGs.
//
//go:embed catalog.json backgrounds objects
var Files embed.FS
