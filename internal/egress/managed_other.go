//go:build !windows

package egress

func readManaged(path string) (Config, error) { return ReadConfig(path) }
