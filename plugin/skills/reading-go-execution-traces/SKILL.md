---
name: reading-go-execution-traces
description: Reads a Go execution trace file (from go test -trace, runtime/trace.Start, /debug/pprof/trace or a trace.FlightRecorder) and reports, as text, where the program's goroutines waited and why - Mutex and RWMutex contention, channel, select, network, syscall and sleep waits by call site, CPU starvation while all Ps were busy, stop-the-world pauses, GC mark assists, and the slowest runtime/trace tasks with what they waited on. Use when a Go service or test is slow and the CPU profile doesn't explain it, when someone has a trace.out file, asks why requests have high latency or tail latency, suspects lock contention, GC pauses or GOMAXPROCS, or wants go tool trace results without a browser.
---

# Reading Go execution traces

A CPU profile shows where a Go program burns CPU. Latency often comes from time a goroutine didn't run: waiting for a lock, a channel, the network, a syscall, a CPU, or the GC. A Go execution trace records all of it, but `go tool trace` opens a browser. `waitedon` reads the trace file and prints the waits by call site, with findings.

## Get a trace

Ask before changing the user's code or calling their running services. Ways to get a trace, from least to most invasive:

- A test or benchmark: `go test -trace=/tmp/trace.out -run TestName ./pkg` (or `-bench`). Check that `go test` passed: a test that crashes before the trace is stopped leaves a cut-off file.
- A service with `net/http/pprof`: `curl -o /tmp/trace.out 'http://HOST:PORT/debug/pprof/trace?seconds=5'` while the slow behavior happens. Pass `--expect-duration 5s` so a cut-off download is refused.
- Code: `runtime/trace.Start(f)` and `trace.Stop()` around the work, or a `trace.FlightRecorder` (Go 1.25+) that writes the last seconds when something is slow.

`runtime/trace.NewTask` and `trace.WithRegion` around requests make the task section say where each slow request spent its time.

## Run the tool

It needs Go 1.22 or newer. It only reads the file.

    sh "${CLAUDE_PLUGIN_ROOT}/scripts/run.sh" [--top N] [--expect-duration D] [--format json] TRACE

- Traces from Go 1.22 through 1.27 are read. Older formats are refused: use `go tool trace` for those.
- `--top N` lists more wait sites (default 5). `--format json` gives every number for further work.
- `--expect-duration D` refuses a trace shorter than 90% of D. Use it whenever you know how long the capture was.

Exit codes: 0 no findings, 1 findings, 2 bad options, 3 the file can't be trusted or has nothing to analyze. With exit 3 there is no result: never describe the program as healthy. Read the error, fix the capture, and run again.

## Read the result

- **Time of the program's goroutines**: running, ready but not running (and how much of that while every P was busy), and waiting by kind, all added up over goroutines, so totals can exceed the trace's length.
- **Waits that ended during the trace, by where they happened**: the call site is the first frame outside the runtime and the standard library's blocking calls, with two callers. Waits on channels, select, network and sleep are often idle work (a worker waiting for jobs, a server waiting for requests). Lock waits never are: a goroutine wanted to run and couldn't.
- **Still waiting when the trace ended**: waits that hadn't ended. Lock waits there for the whole trace can mean a lock that is never released.
- **Tasks**: per task name, median, p90 and slowest, and what the slowest one did.
- Findings: `WO101` lock contention, `WO102` CPU starvation, `WO103` a long stop-the-world pause, `WO104` heavy GC mark assists, `WO105` goroutines waiting on a lock for the whole trace.

## Report

1. Say how long the trace is and what it covers. If the output says the file may be cut between generations, check the duration against how long the user traced.
2. For each finding, give the numbers, the call site (`file:line`) and the fix it suggests. Read the code at that site before proposing a change.
3. For a slow task, say which wait kind dominated and where.
4. Say what the trace doesn't show: anything outside the traced window, and CPU hot spots inside running time (use a CPU profile for those).

## Don't

Don't edit code or start profiling a production service without asking. Don't call the program healthy when the tool exited 3, and don't present the numbers from a single short trace as a steady-state measurement.
