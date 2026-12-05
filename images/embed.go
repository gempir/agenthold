// Package images embeds the pins of the guest image layers, so the server
// knows which harness versions the harnesses layer it ships with contains.
// (This file sits outside images/base and images/harnesses on purpose: it is
// not an input of either layer's cache key.)
package images

import _ "embed"

// HarnessPackages is images/harnesses/package.json (npm harnesses).
//
//go:embed harnesses/package.json
var HarnessPackages []byte

// HarnessVersions is images/harnesses/versions.env (native binary harnesses).
//
//go:embed harnesses/versions.env
var HarnessVersions []byte
