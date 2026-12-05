# 0004: Findings only where a wait is always a cost

**Decision:** findings cover lock waits, CPU waits while every P is busy, stop-the-world pauses and mark assists. Channel, select, network, sleep and syscall waits are listed by site but never become findings.

**Why:** a goroutine waiting for a lock or a CPU wanted to run and couldn't. A goroutine reading an empty channel or waiting on a socket may just be idle: a worker with no job, a server with no request. The trace can't tell the two apart without knowing the program, so the report shows those waits and leaves the judgment to the reader. The thresholds are set so that the healthy example and the `encoding/json` test trace stay quiet, and every number behind them is printed.
