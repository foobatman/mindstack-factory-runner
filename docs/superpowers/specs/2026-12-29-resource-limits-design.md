# Keeping heavy tasks from taking down the Mac

## Why

No task, and no set of tasks, may use so much memory, CPU or disk that the Mac stops working.

## What holds already

Each microVM has 2 virtual CPUs, 4 GiB of memory and a 20 GiB task disk (40 GiB until the owner lowered it), set when it is made
(`msb.Create`). The guest cannot go beyond the first two.

## What is missing

- The number of tasks (4, or 8 from 32 GiB) ignores what the Mac has left: four 4 GiB tasks fill
  a 16 GiB Mac. Free memory is checked only when a task starts, and guests grow afterwards.
- CPU cores are not counted.
- Nothing looks at free disk, and a finished task keeps its disk.

## Design

- Running tasks' limits add up to no more than the Mac's memory less 8 GiB, and its cores less 2.
  One task may always run. The release maximum and `task_limit` still apply.
- No task starts, the first included, while less than 20 GiB is free where the runner keeps its
  files. A held task says so once, with a `low_disk` warning, and starts when there is room.
  `status` to the control plane reports no free slot meanwhile, and `doctor` shows the disk.

## Approaches

1. Cap how many tasks run, leaving 8 GiB and 2 cores (chosen).
2. The same, leaving 4 GiB: more tasks, less room for the developer's own programs.
3. Keep 4 and 8 tasks and add only the disk check: four busy tasks can still take all memory.

The project's coordinator picked 1 for the owner; the numbers are constants in `internal/config`.

## Not covered

A running task can still fill the disk, up to its 20 GiB. Deleting old task disks is task C7.
The two-hour and 4 GiB build and sign-in microVMs are started by the developer and not counted.
