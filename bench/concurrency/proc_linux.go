//go:build linux

package main

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func serveCPU(pid int) (time.Duration, error) {
	if pid <= 0 {
		return 0, fmt.Errorf("no pid")
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, err
	}
	i := strings.LastIndexByte(string(b), ')')
	if i < 0 || i+2 >= len(b) {
		return 0, fmt.Errorf("stat %q", b)
	}
	fields := strings.Fields(string(b[i+2:]))
	// utime is field 14 and stime field 15. After the comm field, field 3
	// (state) is fields[0], so utime is fields[11].
	if len(fields) < 13 {
		return 0, fmt.Errorf("short stat")
	}
	u, err := strconv.ParseInt(fields[11], 10, 64)
	if err != nil {
		return 0, err
	}
	s, err := strconv.ParseInt(fields[12], 10, 64)
	if err != nil {
		return 0, err
	}
	// Linux reports these counters in USER_HZ, which is 100 on every
	// architecture this process can read /proc on.
	const userHZ = 100
	return time.Duration(float64(u+s) / userHZ * float64(time.Second)), nil
}

func hostInfo() Host {
	h := Host{
		Go:       runtime.Version(),
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
		CPUs:     runtime.NumCPU(),
		MaxProcs: runtime.GOMAXPROCS(0),
	}
	if b, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "model name") {
				_, v, ok := strings.Cut(line, ":")
				if ok {
					h.CPUModel = strings.TrimSpace(v)
				}
				break
			}
		}
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "MemTotal:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					if kb, err := strconv.Atoi(fields[1]); err == nil {
						h.MemTotalMiB = kb / 1024
					}
				}
				break
			}
		}
	}
	return h
}

func tempFS(path string) string {
	abs := path
	if abs == "" {
		var err error
		abs, err = os.Getwd()
		if err != nil {
			return ""
		}
	}
	b, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return ""
	}
	bestMount := ""
	best := ""
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		mnt := fields[1]
		if mnt == "/" || strings.HasPrefix(abs, mnt+"/") || abs == mnt {
			if len(mnt) > len(bestMount) {
				bestMount = mnt
				best = fields[2] + " " + fields[0]
			}
		}
	}
	return best
}
