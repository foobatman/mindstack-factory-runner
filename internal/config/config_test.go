package config

import "testing"

func TestLimits(t *testing.T) {
	if MaxTasks(32*1024) != 8 || MaxTasks(16*1024) != 4 {
		t.Fatal("wrong limits")
	}
	if (Config{TaskLimit: 100}).Slots(16*1024) != 4 {
		t.Fatal("config raised the release limit")
	}
	if (Config{TaskLimit: 1}).Slots(64*1024) != 1 {
		t.Fatal("config could not lower the limit")
	}
}

func TestVMStat(t *testing.T) {
	out := "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free:   100.\nPages active: 999.\nPages inactive:  28.\n"
	if got := parseVMStat(out); got != 128*16384 {
		t.Fatal(got)
	}
}
