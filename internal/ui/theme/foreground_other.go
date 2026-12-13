//go:build !unix

package theme

import "os"

// foreground is true where a background job cannot be stopped for asking.
func foreground(*os.File) bool { return true }
