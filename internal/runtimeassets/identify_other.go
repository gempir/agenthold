//go:build !linux && !darwin

package runtimeassets

import "errors"

func identify(string) (fileID, error) { return fileID{}, errors.ErrUnsupported }
