# Roadmap

## Next
- Compare two traces (before and after a change) and report which waits grew
- Name who woke a goroutine: the unblocking stack for each lock and channel wait site
- Regions (`trace.WithRegion`) by name, like tasks
- Test a `trace.FlightRecorder` snapshot end to end

## Later
- Per-P timeline summary: idle Ps while goroutines were runnable, and long syscalls that held a P
- Read the Go 1.21 and older format, through the Go toolchain's old-format converter
- A GitHub Action that runs a benchmark with `-trace` and comments the report on a pull request
