// Package deploy holds the files that go with an installed Cast.
package deploy

import _ "embed"

// Service is the systemd unit.
//
//go:embed cast.service
var Service string
