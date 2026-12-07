//go:build loreframe_embed

package bundledweb

import "embed"

// Files contains the production frontend built from the lockfile.
//
//go:embed dist
var Files embed.FS
