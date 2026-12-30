# Resource Limits Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Running tasks can never add up to more than the Mac can spare.

**Architecture:** `internal/config` computes the slot limit from memory and cores and reads free
disk; `internal/runner` applies both when scheduling and reporting.

**Spec:** `docs/superpowers/specs/2026-12-29-resource-limits-design.md`

## Global Constraints

- `MemoryReserveMiB = 8*1024`, `CPUReserve = 2`, `DiskReserveMiB = 20*1024`; at least one slot.
- Standard library only. `make test` and `make build` for every task.

## Review Focus

- A Mac smaller than the reserve (8 GiB, 2 cores): one task, no unsigned underflow. (Task 1)
- A held task says so once, not at every tick. (Task 2)
- Disk freed again: the held task starts at the next tick. (Task 2)
- Free disk cannot be read: nothing starts, and the log says why. (Task 2)

### Task 1: The slot limit counts memory and cores

**Files:** `internal/config/config.go`, `config_test.go`; callers in `internal/runner`, `cmd/factory-runner/check.go`

**Produces:** `MaxTasks(totalMiB uint64, cpus int) int`, `(Config).Slots(totalMiB uint64, cpus int) int`, `runner.Options.CPUs int` (default `runtime.NumCPU()`)

- [ ] Test `TestLimits` as a table (GiB, cores, slots): (16,10,2), (32,12,5), (32,14,6), (64,20,8), (64,10,4), (24,8,3), (8,8,1), (4,2,1); `task_limit` 1 lowers, 100 does not raise.
- [ ] Run `go test ./internal/config`: fails to compile.
- [ ] Implement, pass, commit.

### Task 2: A full disk holds tasks back

**Files:** `internal/config/disk.go`, `internal/runner/manager.go`, `remote.go`, `resource_test.go`, `protocol/event.go`, `check.go`

**Produces:** `(Dir).FreeDiskMiB() (uint64, error)`, `runner.Options.FreeDisk func() (uint64, error)`, `protocol.WarnLowDisk = "low_disk"`

- [ ] Tests: `TestLowDiskHoldsTasks` (queued, one `low_disk` warning after several ticks, `Report` free 0, runs after disk is freed), `TestUnreadableDiskHoldsTasks`, `TestRunningTasksStayWithinTheMac` (16 GiB, 10 cores, three tasks: two run).
- [ ] Run `go test ./internal/runner`: fails.
- [ ] Implement, pass, commit.

### Task 3: Documentation

- [ ] README, `docs/architecture.md` (protection table), `docs/tasks.md`; `make test build`; commit.
