//go:build !linux

package main

import (
	"runtime"
	"time"
)

func serveCPU(pid int) (time.Duration, error) {
	return 0, nil
}

func hostInfo() Host {
	return Host{
		Go:       runtime.Version(),
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
		CPUs:     runtime.NumCPU(),
		MaxProcs: runtime.GOMAXPROCS(0),
	}
}

func tempFS(path string) string { return "" }
