//go:build !unix

package setup

func hardLinks(string) uint64 { return 0 }
