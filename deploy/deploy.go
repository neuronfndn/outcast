// Package deploy holds the files that go with an installed Cast.
package deploy

import "embed"

//go:embed cast.service cast-update.service cast-update.path
var files embed.FS

// Units are the systemd units, by name.
func Units() map[string][]byte {
	out := map[string][]byte{}
	for _, n := range []string{"cast.service", "cast-update.service", "cast-update.path"} {
		b, err := files.ReadFile(n)
		if err != nil {
			panic(err) // it is in this program
		}
		out[n] = b
	}
	return out
}
