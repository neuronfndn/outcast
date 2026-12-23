// Package version names the build that is running.
package version

import "runtime/debug"

// String is the tag that this was built from, such as v0.1.0. Go fills it in
// from Git; between tags it also names the commit.
func String() string {
	if b, ok := debug.ReadBuildInfo(); ok && b.Main.Version != "" {
		return b.Main.Version
	}
	return "(devel)"
}
