package config

import (
	"os/exec"
	"strconv"
	"strings"
)

// Memory returns total and currently available memory in MiB.
func Memory() (total, free uint64, err error) {
	out, err := exec.Command("/usr/sbin/sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return 0, 0, err
	}
	b, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return 0, 0, err
	}
	vm, err := exec.Command("/usr/bin/vm_stat").Output()
	if err != nil {
		return 0, 0, err
	}
	return b >> 20, parseVMStat(string(vm)) >> 20, nil
}
