package config

import (
	"os"
	"strconv"
	"strings"
)

// Memory returns total and currently available memory in MiB.
func Memory() (total, free uint64, err error) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		kib, _ := strconv.ParseUint(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			total = kib >> 10
		case "MemAvailable:":
			free = kib >> 10
		}
	}
	return total, free, nil
}
