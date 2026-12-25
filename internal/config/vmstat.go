package config

import (
	"regexp"
	"strconv"
	"strings"
)

var pageSizeRe = regexp.MustCompile(`page size of (\d+) bytes`)

// parseVMStat estimates reclaimable bytes from macOS vm_stat output.
func parseVMStat(s string) uint64 {
	page := uint64(16384)
	if m := pageSizeRe.FindStringSubmatch(s); m != nil {
		page, _ = strconv.ParseUint(m[1], 10, 64)
	}
	var pages uint64
	for _, line := range strings.Split(s, "\n") {
		name, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch name {
		case "Pages free", "Pages inactive", "Pages speculative", "Pages purgeable":
			n, _ := strconv.ParseUint(strings.Trim(val, " ."), 10, 64)
			pages += n
		}
	}
	return pages * page
}
