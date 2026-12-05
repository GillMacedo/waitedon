# Changelog

All notable changes are documented here, in [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) format. This project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.1.0] - 2026-12-05

### Added
- Read Go execution traces in the `go 1.22`, `go 1.23`, `go 1.25` and `go 1.26` formats (Go 1.22 to 1.27) with a copy of the Go toolchain's trace parser.
- Report the program's goroutine time (running, runnable, runnable while all Ps were busy, waiting by kind), waits by call site, waits still open at the end, scheduler latency, GC cycles, stop-the-world pauses and mark assists.
- Name `sync` waits by call (`Mutex.Lock`, `RWMutex.Lock`, `RWMutex.RLock`, `WaitGroup.Wait`, `Cond.Wait`) and runtime GC semaphores.
- Summarize `runtime/trace` tasks by name and break down the slowest one.
- Findings WO101 (lock contention), WO102 (CPU starvation), WO103 (long stop-the-world pause), WO104 (heavy mark assists) and WO105 (lock wait for the whole trace), text and JSON output, `--fail-on` and `--expect-duration`.
- Exit code 3, with no result, for empty, garbage, cut-off, corrupt or failed-command input, old and unknown trace formats, and traces where no program goroutine ran.
- Stricter parser checks that refuse a cut-off last generation which the upstream parser accepts.
- `reading-go-execution-traces` skill and plugin manifest.
