package nativehost

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
)

// Elsewhere is the root of the tree path is a file of, when that is an
// installation of product other than the one whose VarDir is varDir: a tree
// under --root and the machine's installation keep the names the host's
// service manager gives a product's services (#857). An installation keeps
// its files under its VarDir, <root>/var/lib/<product> (domain.PathsUnder),
// and a path in no installation's tree is in none other. Windows names a
// file alike in any case, and so does a Mac by default, so the tree is found
// in any.
func Elsewhere(path, varDir, product string) (string, bool) {
	tree := string(filepath.Separator) + filepath.Join("var", "lib", product)
	i := strings.LastIndex(foldASCII(path), foldASCII(tree+string(filepath.Separator)))
	if i < 0 || sameDir(path[:i]+tree, varDir) {
		return "", false
	}
	return path[:i], true
}

// foldASCII lowers the bytes A to Z alone, which keeps every byte where it
// was, so an index into the folded string is one into the original.
func foldASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// sameDir compares two directories as the platform does: Windows' paths
// differ in case alone, and a link names the directory it points to, as a
// Mac's /var does /private/var.
func sameDir(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b || goruntime.GOOS == "windows" && strings.EqualFold(a, b) {
		return true
	}
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
}

// Held refuses a service name the host's service manager holds for the
// installation of product under root, which Elsewhere found: the manager
// names a service by the product alone, so the two installations cannot both
// run their services under it, and neither replaces the other's (#857).
func Held(manager, name, root, product, byHand string) error {
	who := "the installation of " + product + " under " + root
	if sameDir(domain.PathsUnder(root, product).VarDir, domain.DefaultPaths(product).VarDir) {
		who = "the machine's installation of " + product
	}
	return domain.Preflight(nil, "%s holds %s for %s, and this installation would replace it", manager, name, who).
		WithHint("%s names a service by its product alone, so two installations of %s cannot both run under it: "+
			"remove that installation first, or, where its tree is gone, %s", manager, product, byHand)
}
