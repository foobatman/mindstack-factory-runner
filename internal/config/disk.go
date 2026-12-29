package config

import "syscall"

// FreeDiskMiB is the free space where the runner keeps its files, the task disks
// among them.
func (d Dir) FreeDiskMiB() (uint64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(d.Path("vms"), &s); err != nil {
		return 0, err
	}
	return uint64(s.Bavail) * uint64(s.Bsize) >> 20, nil
}
