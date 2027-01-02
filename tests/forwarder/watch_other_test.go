//go:build !linux && !windows

package forwarder

import "testing"

func watchOpens(*testing.T, string) func() bool { return func() bool { return false } }
