package config

import (
	"fmt"
	"slices"
	"sync"
	"testing"
)

// The tasks' limits together leave the Mac its reserve, and one may always run.
func TestLimits(t *testing.T) {
	for _, c := range []struct{ gib, cpus, want int }{
		{16, 10, 2}, {32, 12, 5}, {32, 14, 6}, {64, 20, 8}, {64, 10, 4}, {24, 8, 3},
		{8, 8, 1}, {4, 2, 1}, {16, 1, 1},
	} {
		if got := MaxTasks(uint64(c.gib)*1024, c.cpus); got != c.want {
			t.Errorf("%d GiB, %d cores: %d slots, want %d", c.gib, c.cpus, got, c.want)
		}
	}
	if (Config{TaskLimit: 100}).Slots(16*1024, 10) != 2 {
		t.Error("config raised the release limit")
	}
	if (Config{TaskLimit: 1}).Slots(64*1024, 20) != 1 {
		t.Error("config could not lower the limit")
	}
}

func TestVMStat(t *testing.T) {
	out := "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free:   100.\nPages active: 999.\nPages inactive:  28.\n"
	if got := parseVMStat(out); got != 128*16384 {
		t.Fatal(got)
	}
}

// "repo add", "repo remove" and the control plane can change the list at once.
func TestApprovalsAtTheSameTimeAreAllKept(t *testing.T) {
	t.Setenv("FACTORY_HOME", t.TempDir())
	dir, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	const n = 20
	if err := dir.Save(Config{TaskLimit: 3}); err != nil {
		t.Fatal(err)
	}
	for i := range n {
		if added, err := dir.ApproveRepo(fmt.Sprintf("old/r%d", i)); err != nil || !added {
			t.Fatal(added, err)
		}
	}
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if added, err := dir.ApproveRepo(fmt.Sprintf("new/r%d", i)); err != nil || !added {
				t.Error(added, err)
			}
		}()
		go func() {
			defer wg.Done()
			if err := dir.RemoveRepo(fmt.Sprintf("OLD/r%d", i)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	c, err := dir.Load()
	if err != nil || len(c.Repos) != n || c.TaskLimit != 3 {
		t.Fatalf("%d approved, want %d: %+v %v", len(c.Repos), n, c, err)
	}
	for i := range n {
		if !c.RepoApproved(fmt.Sprintf("new/r%d", i)) {
			t.Errorf("new/r%d was lost", i)
		}
	}
}

func TestApprovingTwiceAddsOnce(t *testing.T) {
	t.Setenv("FACTORY_HOME", t.TempDir())
	dir, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		repo      string
		added, ok bool
	}{{"o/r", true, true}, {"o/r", false, true}, {"O/R", false, true}, {"../etc", false, false}, {"", false, false}} {
		if added, err := dir.ApproveRepo(c.repo); added != c.added || (err == nil) != c.ok {
			t.Errorf("%q: %v %v", c.repo, added, err)
		}
	}
	if c, err := dir.Load(); err != nil || !slices.Equal(c.Repos, []string{"o/r"}) {
		t.Errorf("%+v %v", c, err)
	}
}
