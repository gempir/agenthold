//go:build !linux

package runtimeassets

import "errors"

// Without a boot id nothing is recorded, and every start verifies in full.
var bootID = func() (string, error) { return "", errors.ErrUnsupported }

func lowerThreadPriority() {}
