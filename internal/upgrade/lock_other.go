//go:build !unix

package upgrade

func tryLock(string) (func(), bool, error) { return func() {}, true, nil }
