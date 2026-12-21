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
	return elsewhere(path, varDir, filepath.Join("var", "lib", product))
}

// ElsewhereOpt is Elsewhere for a path under an installation's OptDir,
// <root>/opt/<product>, where its releases are.
func ElsewhereOpt(path, optDir, product string) (string, bool) {
	return elsewhere(path, optDir, filepath.Join("opt", product))
}

// elsewhere is the root of the tree path is a file of, when its directory sub,
// below that root, is not dir.
func elsewhere(path, dir, sub string) (string, bool) {
	tree := string(filepath.Separator) + sub
	i := strings.LastIndex(foldASCII(path), foldASCII(tree+string(filepath.Separator)))
	if i < 0 || sameDir(path[:i]+tree, dir) {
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
	return domain.Preflight(nil, "%s holds %s for %s, and this installation would replace it", manager, name,
		whose(root, product)).
		WithHint("%s names a service by its product alone, so two installations of %s cannot both run under it: "+
			"remove that installation first, or, where its tree is gone, %s", manager, product, byHand)
}

// Runs refuses an installation of product on a host where manager runs name
// for the installation under root, which Elsewhere found. What a runtime makes
// on the host is named by the product alone, so a tree under --root and the
// machine's installation would share it: its group and secrets, its labels'
// disables, its project. A host runs a product from one tree only (#871 to
// #874).
func Runs(manager, name, root, product, byHand string) error {
	return domain.Preflight(nil, "%s runs %s for %s, and a host runs %s from one tree only", manager, name,
		whose(root, product), product).
		WithHint("%s names what it runs by the product alone: remove that installation first, or, where its "+
			"tree is gone, %s", manager, byHand)
}

// whose names the installation of product under root: the machine's, or the
// one under that root.
func whose(root, product string) string {
	if sameDir(domain.PathsUnder(root, product).VarDir, domain.DefaultPaths(product).VarDir) {
		return "the machine's installation of " + product
	}
	return "the installation of " + product + " under " + root
}
