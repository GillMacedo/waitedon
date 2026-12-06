# waitedon: read a Go execution trace as text and see where goroutines waited

[![CI](https://github.com/GillMacedo/waitedon/actions/workflows/ci.yml/badge.svg)](https://github.com/GillMacedo/waitedon/actions/workflows/ci.yml) [![MIT license](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

**A Claude Code skill and Go CLI for Go developers chasing latency. It reads the trace file from `go test -trace`, `runtime/trace`, `/debug/pprof/trace` or a `trace.FlightRecorder` and prints where the program's goroutines waited: Mutex and RWMutex contention, channel, select, network, syscall and sleep waits by call site, CPU starvation, stop-the-world pauses, GC mark assists, and what the slowest `runtime/trace` tasks waited on. No browser needed.**

A CPU profile shows where a Go program burns CPU. A slow request often burns little: it waits for a lock, a channel, the network, a CPU or the GC. The Go execution trace records every one of those waits, but `go tool trace` shows them in a browser, one view at a time, and `go tool trace -pprof=sync` gives a profile per kind of wait. An agent in a terminal, or a CI job, can use neither well.

`waitedon` reads the trace with a copy of the Go toolchain's own trace parser, adds up each goroutine's time, groups the waits by where they happened, and flags lock contention, CPU starvation, long stop-the-world pauses and heavy GC assists. It refuses files it can't trust: empty, garbage, cut off, a failed command's output, or the partial trace of a program that crashed before `trace.Stop`.

## What you can ask Claude

- "Here's a trace.out from our slow endpoint. Where did the time go?"
- "Is this service waiting on a lock? Which one?"
- "p99 latency doubled when we lowered the CPU limit. Does the trace show CPU starvation?"
- "Capture a 5 second trace from localhost:6060 and tell me what the slowest requests waited on."
- "Are GC pauses or mark assists hurting this benchmark?"

## Install

As a Claude Code plugin:

    claude plugin marketplace add GillMacedo/waitedon
    claude plugin install waitedon@waitedon-marketplace

The skill builds the tool from source with Go 1.22 or newer. It has no dependencies and needs no network. To run it yourself, clone the repo and use `go run ./plugin/scripts TRACE`, or `sh plugin/scripts/run.sh TRACE` from any folder.

## Example

`examples/lockwait` runs 12 clients whose requests go through one cache guarded by a `sync.Mutex`. On a miss, `get` computes the value while it holds the lock, for about 200µs. Each request is a `runtime/trace` task. The trace was recorded with Go 1.27.4:

    $ go run ./plugin/scripts --fail-on never examples/lockwait/trace.out
    waitedon: examples/lockwait/trace.out, go 1.26 trace format, 304ms, GOMAXPROCS 10, 13 goroutines (13 ran)

    Time of the program's goroutines, added up
      running 303ms, ready to run but not running 28.6ms (0 of it while all Ps were busy)
      CPU use: 10% of 10 Ps, counting the runtime's goroutines
      waiting: Mutex.Lock 1.77s, sleep 1.51s, WaitGroup.Wait 304ms
      scheduler: 4391 waits for a CPU, slowest 1% 23.7µs or more, longest 744µs
      GC: 0 cycles, 1 stop-the-world pause (2.3µs in total, longest 2.3µs for start trace), mark assists 0

    Waits that ended during the trace, by where they happened
        1.77s  Mutex.Lock, 1468 waits by 12 goroutines, longest 2.46ms
             main.(*cache).get github.com/GillMacedo/waitedon/examples/lockwait/main.go:35
             main.handle.func1 github.com/GillMacedo/waitedon/examples/lockwait/main.go:73
             runtime/trace.WithRegion runtime/trace/annotation.go:141
        1.51s  sleep, 1469 waits by 12 goroutines, longest 2.9ms
             main.main.func1 github.com/GillMacedo/waitedon/examples/lockwait/main.go:103
        304ms  WaitGroup.Wait, 1 wait by 1 goroutine, longest 304ms
             main.main github.com/GillMacedo/waitedon/examples/lockwait/main.go:107

    Tasks (runtime/trace.NewTask)
      request: 1469 complete, median 1.44ms, p90 1.46ms, slowest 2.72ms
        slowest (task 12): running 232µs, waiting for a CPU 25.3µs, Mutex.Lock 2.46ms
        longest wait: 2.46ms Mutex.Lock at
          main.(*cache).get github.com/GillMacedo/waitedon/examples/lockwait/main.go:35
          main.handle.func1 github.com/GillMacedo/waitedon/examples/lockwait/main.go:73
          runtime/trace.WithRegion runtime/trace/annotation.go:141

    WARN WO101 Lock contention: goroutines waited 1.77s in Mutex.Lock at main.(*cache).get during the 304ms trace, so on average 5.8 goroutines were waiting for it at any moment
      1468 waits by 12 goroutines, longest 2.46ms
      main.(*cache).get github.com/GillMacedo/waitedon/examples/lockwait/main.go:35
      main.handle.func1 github.com/GillMacedo/waitedon/examples/lockwait/main.go:73
      runtime/trace.WithRegion runtime/trace/annotation.go:141
      Fix: Hold the lock for less time: compute outside it and lock only to read or store, shard the data, or use sync.RWMutex if most callers only read.

    Result: 1 finding.
    waitedon covers only the 304ms in this trace. Waits for idle work, such as a worker reading an empty channel or a server waiting for requests, are listed but are not problems.

`--fail-on never` is here only so the README's examples exit 0. Without it, findings exit 1.

The lock total matches `go tool trace -pprof=sync` on the same file: 1774.93ms on `sync.(*Mutex).Lock`. The same program with `-fixed` computes outside the lock and locks only to read and store. Same clients, same work:

    $ go run ./plugin/scripts examples/lockwait/fixed.out
    waitedon: examples/lockwait/fixed.out, go 1.26 trace format, 301ms, GOMAXPROCS 10, 13 goroutines (13 ran)

    Time of the program's goroutines, added up
      running 369ms, ready to run but not running 96ms (0 of it while all Ps were busy)
      CPU use: 12% of 10 Ps, counting the runtime's goroutines
      waiting: sleep 3.14s, WaitGroup.Wait 300ms, Mutex.Lock 12.7µs, chan receive 4.16µs
      scheduler: 1827 waits for a CPU, slowest 1% 219µs or more, longest 463µs
      GC: 1 cycle, 2 stop-the-world pauses (54.4µs in total, longest 48.6µs for GC sweep termination), mark assists 0

    Waits that ended during the trace, by where they happened
        3.14s  sleep, 1800 waits by 12 goroutines, longest 2.37ms
             main.main.func1 github.com/GillMacedo/waitedon/examples/lockwait/main.go:103
        300ms  WaitGroup.Wait, 1 wait by 1 goroutine, longest 300ms
             main.main github.com/GillMacedo/waitedon/examples/lockwait/main.go:107
       8.77µs  Mutex.Lock, 3 waits by 3 goroutines, longest 4.16µs
             main.(*cache).getFixed github.com/GillMacedo/waitedon/examples/lockwait/main.go:54
             main.(*cache).get github.com/GillMacedo/waitedon/examples/lockwait/main.go:33
             main.handle.func1 github.com/GillMacedo/waitedon/examples/lockwait/main.go:73
       4.16µs  chan receive, 10 waits by 1 goroutine, longest 1.66µs
             runtime/trace.(*traceMultiplexer).removingSubscriber runtime/trace/subscribe.go:126
             runtime/trace.(*traceMultiplexer).unsubscribeTraceStartWriter runtime/trace/subscribe.go:93
             runtime/trace.Stop runtime/trace/trace.go:125
       3.97µs  Mutex.Lock, 1 wait by 1 goroutine, longest 3.97µs
             main.(*cache).getFixed github.com/GillMacedo/waitedon/examples/lockwait/main.go:47
             main.(*cache).get github.com/GillMacedo/waitedon/examples/lockwait/main.go:33
             main.handle.func1 github.com/GillMacedo/waitedon/examples/lockwait/main.go:73

    Tasks (runtime/trace.NewTask)
      request: 1800 complete, median 202µs, p90 206µs, slowest 417µs
        slowest (task 1171): running 209µs, waiting for a CPU 204µs, Mutex.Lock 3.97µs
        longest wait: 3.97µs Mutex.Lock at
          main.(*cache).getFixed github.com/GillMacedo/waitedon/examples/lockwait/main.go:47
          main.(*cache).get github.com/GillMacedo/waitedon/examples/lockwait/main.go:33
          main.handle.func1 github.com/GillMacedo/waitedon/examples/lockwait/main.go:73

    Result: no findings. No lock wait, CPU wait, stop-the-world pause or GC assist crossed the thresholds in the README.
    waitedon covers only the 301ms in this trace. Waits for idle work, such as a worker reading an empty channel or a server waiting for requests, are listed but are not problems.

`examples/starved` runs 8 CPU-bound batch goroutines next to 4 request goroutines on 2 Ps. Each request needs 50µs of CPU and one call to a backend goroutine:

    $ go run ./plugin/scripts --fail-on never examples/starved/trace.out
    waitedon: examples/starved/trace.out, go 1.26 trace format, 311ms, GOMAXPROCS 2, 14 goroutines (14 ran)

    Time of the program's goroutines, added up
      running 605ms, ready to run but not running 2.51s (2.51s of it while all Ps were busy)
      CPU use: 97% of 2 Ps, counting the runtime's goroutines
      waiting: sleep 339ms, WaitGroup.Wait 311ms, chan send 260ms, chan receive 239ms
      scheduler: 80 waits for a CPU, slowest 1% 119ms or more, longest 119ms
      GC: 0 cycles, 1 stop-the-world pause (1.6µs in total, longest 1.6µs for start trace), mark assists 0

    Waits that ended during the trace, by where they happened
        311ms  WaitGroup.Wait, 1 wait by 1 goroutine, longest 311ms
             main.main github.com/GillMacedo/waitedon/examples/starved/main.go:85
        260ms  chan send, 6 waits by 4 goroutines, longest 78.4ms
             main.main.func3 github.com/GillMacedo/waitedon/examples/starved/main.go:77
        177ms  sleep, 9 waits by 1 goroutine, longest 32ms
             main.main.func2 github.com/GillMacedo/waitedon/examples/starved/main.go:65
        177ms  chan receive, 9 waits by 4 goroutines, longest 32ms
             main.main.func3 github.com/GillMacedo/waitedon/examples/starved/main.go:78
        162ms  sleep, 9 waits by 4 goroutines, longest 30ms
             main.main.func3 github.com/GillMacedo/waitedon/examples/starved/main.go:81
      ... 1 more (--top)

    Tasks (runtime/trace.NewTask)
      request: 9 complete, median 30.1ms, p90 180ms, slowest 180ms
        slowest (task 1): running 56.5µs, waiting for a CPU 77ms, chan send 71.3ms, chan receive 32ms
        longest wait: 71.3ms chan send at
          main.main.func3 github.com/GillMacedo/waitedon/examples/starved/main.go:77

    WARN WO102 CPU starvation: ready goroutines waited 2.51s while all 2 Ps were busy, 415% of the 605ms they ran; the slowest 1% of waits took 119ms or more
      GOMAXPROCS 2, CPU use 97% of 2 Ps, longest wait 119ms
      Fix: The program needs more CPU than it gets: raise GOMAXPROCS or the CPU limit, cut CPU work on the hot path, or run fewer CPU-bound goroutines at once.

    Result: 1 finding.
    waitedon covers only the 311ms in this trace. Waits for idle work, such as a worker reading an empty channel or a server waiting for requests, are listed but are not problems.

The slowest request ran for 56.5µs and waited 77ms for a CPU, then 71.3ms more to hand its call to the backend goroutine, which was itself waiting for a CPU. `examples/allocs` gets `WO104` from mark assists with `GOGC=25`.

### On real code

`tests/testdata/real/sync.out` is a trace of the Go standard library's own `sync` tests (`go test -trace -run 'TestMutex|TestRWMutex' sync`, Go 1.27.4). `TestMutexFairness` makes goroutines fight over one Mutex on purpose:

    $ go run ./plugin/scripts --fail-on never --top 3 tests/testdata/real/sync.out
    waitedon: tests/testdata/real/sync.out, go 1.26 trace format, 108ms, GOMAXPROCS 4, 92 goroutines (92 ran)

    Time of the program's goroutines, added up
      running 13.1ms, ready to run but not running 23.3ms (3.44ms of it while all Ps were busy)
      CPU use: 3% of 4 Ps, counting the runtime's goroutines
      waiting: chan receive 115ms, sleep 78.7ms, select 59.6ms, Mutex.Lock 40.1ms, syscall 39ms, network 37.5ms, RWMutex.Lock 3.28ms, RWMutex.RLock 1.79ms
      scheduler: 5931 waits for a CPU, slowest 1% 66.5µs or more, longest 617µs
      GC: 0 cycles, 5 stop-the-world pauses (753µs in total, longest 543µs for GOMAXPROCS), mark assists 0

    Waits that ended during the trace, by where they happened
        108ms  chan receive, 4 waits by 1 goroutine, longest 59.6ms
             testing.(*T).Run testing/testing.go:2268
             testing.runTests.func1 testing/testing.go:2744
             testing.tRunner testing/testing.go:2195
       59.6ms  select, 1 wait by 1 goroutine, longest 59.6ms
             sync_test.TestMutexFairness sync/mutex_test.go:223
             testing.tRunner testing/testing.go:2195
       59.3ms  sleep, 30 waits by 1 goroutine, longest 2.24ms
             sync_test.TestMutexFairness.func1 sync/mutex_test.go:205
      ... 25 more (--top)

    WARN WO101 Lock contention: goroutines waited 40.1ms in Mutex.Lock at sync_test.TestMutexFairness.func2 during the 108ms trace, so on average 0.37 goroutines were waiting for it at any moment
      21 waits by 1 goroutine, longest 2.24ms
      sync_test.TestMutexFairness.func2 sync/mutex_test.go:218
      Fix: Hold the lock for less time: compute outside it and lock only to read or store, shard the data, or use sync.RWMutex if most callers only read.

    Result: 1 finding.
    waitedon covers only the 108ms in this trace. Waits for idle work, such as a worker reading an empty channel or a server waiting for requests, are listed but are not problems.

`go tool trace -pprof=sync` on the same file gives the same lock total, 45.13ms across `Mutex.Lock`, `RWMutex.Lock` and `RWMutex.RLock`. It attributes 2.01ms to `Mutex.Lock` that `waitedon` lists as `RWMutex.Lock`, because a writer first waits on the RWMutex's internal Mutex. A trace of `encoding/json`'s tests (`tests/testdata/real/json.out`) gets no findings.

### Input it refuses

A test that panics before `trace.Stop` leaves a cut-off trace. `go run` turns every failing exit code into 1, so build the binary when you need the exact code:

    ./waitedon tests/testdata/go1.27/panic.out
    waitedon: can't trust this input, so there is no result.
    tests/testdata/go1.27/panic.out: can't read the trace: incomplete generation found; trace likely truncated. The file may be cut off or corrupt: copy or capture it again

That exits 3 with nothing on stdout. So does the `go test` output of the same run passed in place of the trace:

    ./waitedon tests/testdata/go1.27/panic.log
    waitedon: can't trust this input, so there is no result.
    tests/testdata/go1.27/panic.log: starts like the output of a failed command, not a Go execution trace: "--- FAIL: TestPanics (1.51s)". Run the command that writes the trace again and check that it succeeds

`go tool trace -d=parsed` from Go 1.27.4 reads the cut-off traces of that crashed run, recorded with Go 1.25 and Go 1.27, without an error. `waitedon`'s copy adds two checks, described in [docs/decisions/0003-stricter-parser.md](docs/decisions/0003-stricter-parser.md).

## Get a trace

- **A test or benchmark:** `go test -trace=trace.out -run TestName ./pkg`. Check that `go test` passed.
- **A running service** with `net/http/pprof`: `curl -o trace.out 'http://localhost:6060/debug/pprof/trace?seconds=5'` while the slow behavior happens, then `waitedon --expect-duration 5s trace.out`.
- **In code:** `trace.Start(f)` and `trace.Stop()` around the work, or a `trace.FlightRecorder` (Go 1.25+) that writes the last seconds when a request is slow.

Wrap requests in `trace.NewTask` and `trace.WithRegion` and the Tasks section shows where the slowest one spent its time.

## Usage

    waitedon [--top N] [--format text|json] [--fail-on warn|never]
             [--expect-duration D] TRACE

- `TRACE` is a trace from Go 1.22 to 1.27 (trace formats `go 1.22`, `go 1.23`, `go 1.25` and `go 1.26`; Go 1.24 writes `go 1.23` and Go 1.27 writes `go 1.26`). Go 1.21 and older formats are refused: open those with `go tool trace`.
- `--top N` lists N wait sites (default 5).
- `--expect-duration D` refuses a trace shorter than 90% of D. Use it when you know how long you traced.
- `--format json` prints every number, for scripts and agents.

| Exit code | Meaning |
|---|---|
| 0 | No findings, or `--fail-on never` |
| 1 | Findings |
| 2 | Bad options |
| 3 | The trace can't be trusted or has nothing to analyze. No result is printed, whatever `--fail-on` says |

Exit 3 covers missing files and folders, empty files, text (with a specific message when it starts like the output of `go build`, `go test`, a panic, `curl` or the pprof endpoint), gzip files such as pprof profiles, random data, Go 1.21 and older formats, unknown newer formats, any parse error (cut off, corrupt, bytes changed, two traces glued together), traces in which no goroutine of the program ran, and traces shorter than `--expect-duration` allows.

## How it reads a trace

- **Where a wait happened** is the first frame outside the runtime and the standard library's blocking calls (`sync`, `time`, `os`, `net`, `bufio`, `io`, `syscall`, `internal/...`), plus two callers.
- **What it waited on** is the runtime's block reason (`chan receive`, `select`, `network`, `sleep`, ...). For `sync` waits, the call: `Mutex.Lock`, `RWMutex.Lock`, `RWMutex.RLock`, `WaitGroup.Wait`, `Cond.Wait`, or a runtime semaphore such as the GC's.
- **The program's goroutines** are all goroutines except the runtime's (entry function in `runtime.`, other than `runtime.main`) and the tracer's (`runtime/trace.`).
- **Waits that ended** are listed by site. Waits still open when the trace ended are listed apart, because their length is unknown. A wait that began before the trace started counts from the start, and the line says how many did.
- **Ready but not running** is time a goroutine was runnable. The part while every P was running a goroutine is a wait for a CPU; the rest is usually the time to wake a thread.
- **Mark assists** count only the time the goroutine was running inside the assist, because a goroutine stays in the assist range while it waits for marking work.
- **Tasks** use the same parser's task summary: each task's goroutines, clipped to the task's start and end.

## Findings

| Code | Meaning | Threshold |
|---|---|---|
| WO101 | Lock contention at one call site | Waits that ended add up to at least 10% of the trace's length (on average 0.1 goroutines waiting) |
| WO102 | CPU starvation | Runnable time while every P was busy is at least 25% of the running time, and the slowest 1% of CPU waits took at least 1ms |
| WO103 | A long stop-the-world pause | One pause of at least 10ms. The pauses for starting and stopping the trace don't count |
| WO104 | Heavy GC mark assists | Running time in mark assists is at least 10% of the program's running time |
| WO105 | Goroutines waited on a lock for the whole trace | In a trace of at least 100ms. A goroutine dump shows who holds the lock |

The thresholds are judgment calls, set so that the healthy example and the `encoding/json` test trace stay quiet. Every number behind them is printed, so you can judge a trace below them too.

## How it compares

- **`go tool trace`** (part of Go) has the full detail in a browser UI, and `-pprof=net|sync|syscall|sched` writes one profile per kind of wait. `waitedon` uses the same parser and agrees with those profiles, but prints every kind in one text report with call sites, open waits, tasks and findings.
- **[gotraceui](https://github.com/dominikh/gotraceui)** (MIT) is a desktop UI for exploring traces by hand.
- **[trace2sqlite](https://github.com/danp/trace2sqlite)** (MIT) loads a trace into SQLite for your own queries.
- GitHub searches on 2026-12-05 for Go execution trace analyzers, CLIs and MCP servers found no tool that summarizes a trace as text with findings.

## Limits

- **A cut between two generations can't be detected.** The runtime writes a trace in generations, by default one per second. A file that ends exactly between two of them is a valid, shorter trace. This is what a program that crashes before `trace.Stop` leaves on Go 1.22 to 1.24, when the crash comes after a generation was flushed: `tests/testdata/go1.22/panic.out` is one. For traces of 950ms or more, or with several generations, the output says so; pass `--expect-duration` to refuse a short file. Every other cut tested exits 3.
- **Idle waits look like waits.** A worker reading an empty channel and a server waiting for a request are listed by site like any wait. Only lock waits, CPU waits, pauses and assists become findings.
- **Only the traced window.** A 5 second trace of a service under light load says little about its behavior at peak.
- **Running time isn't broken down.** For hot spots inside running time, use a CPU profile.
- **Static thresholds.** See above.
- **Goroutines with no stack in the trace** (some that existed before the trace started and never changed state) can't be named, so they aren't counted as the program's.

## FAQ

**How do I read a Go trace.out file without a browser?** Run `waitedon trace.out`. It prints where goroutines waited, by call site, and the findings. `go tool trace -pprof=sync trace.out` gives one profile of sync waits if you want pprof's views.

**How do I find mutex contention in Go?** The mutex profile (`runtime.SetMutexProfileFraction`) samples contention. An execution trace records every wait with its stack, and `waitedon` adds them up per call site and flags sites where goroutines spent at least 10% of the trace waiting.

**Why is my Go service slow when CPU usage is low?** Often because goroutines wait: on a lock, a channel, the network, or the GC. A trace shows those waits; a CPU profile doesn't.

**Is my Go program CPU starved, or is GOMAXPROCS too low?** If goroutines spend a long time runnable while every P is busy, yes. `WO102` reports it, with GOMAXPROCS and the slowest waits.

**Does it work with the Go 1.25 flight recorder?** It reads the Go 1.25 and 1.26 trace formats, which [`trace.FlightRecorder.WriteTo`](https://pkg.go.dev/runtime/trace#FlightRecorder.WriteTo) writes. The integration tests read a committed snapshot recorded with Go 1.27.4, verify its request tasks and channel waits, and cut it at every batch boundary. To record the example yourself with Go 1.25 or newer, run `go run -trimpath ./examples/flightrecorder -o flightrecorder.out`.

**Does it need network access or connect to my service?** No. It reads one file. The skill may suggest `curl` to fetch a trace from a pprof endpoint, and asks first.

**Is it an MCP server?** No. It's a skill with a Go program and a script that builds it, so Go is all it needs.

## Tested on

- Unit tests for wait classification (Mutex, RWMutex writer and reader locks, `sync.Pool`'s internal Mutex, `internal/sync` frames from Go 1.24+, park frames, runtime GC semaphores), call sites, which goroutines count, durations, percentiles, busy-P intervals, header checks, exit codes and options.
- Integration tests build the binary and run it on the four examples, on the same program traced with Go 1.22.12, 1.24.0, 1.25.0 and 1.27.4 (one trace per trace format), and on traces of the Go standard library's `sync` and `encoding/json` tests. Lock totals are compared with what `go tool trace -pprof=sync` printed for the same files, and all five match to 0.01ms.
- The four example traces, each version's trace, the `sync` test trace, two multi-generation traces and a `trace.FlightRecorder` snapshot are cut after every batch and at about 150 other points each. Every cut exits 3 with nothing on stdout, with and without `--fail-on never`, except cuts exactly between generations, which print the note and are refused with `--expect-duration`.
- Traces of `go test -trace` runs whose test panicked after 1.5s: Go 1.25 and 1.27 exit 3 (`go tool trace -d=parsed` reads both without an error), and Go 1.22 is a valid first generation, as described in Limits. Empty files, random bytes, text from failed `go build`, `go test`, `go` and `curl` runs, a pprof endpoint error, a trace with flipped bytes, a trace glued to itself, a header alone, a trace with random bytes inserted and a trace from a program that stopped tracing right after starting it all exit 3.
- Tests pass with `-race` on Go 1.22.12 and Go 1.27.4, on linux/arm64. CI runs them on linux/amd64 with Go 1.22 and the latest Go.
- Not tested: traces from macOS or Windows, traces of production services, and a fresh Claude session using the skill.

## Contributing

Contributions are welcome, from people and from people working with AI agents. See [CONTRIBUTING.md](CONTRIBUTING.md). Good first issues are [listed here](https://github.com/GillMacedo/waitedon/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22).

### How pull requests work

1. **Open a PR.** Fork the repo, work on a branch, and keep it to one change. Write a title that says what changes for users, because it becomes the changelog line: `feat:` goes under Added and `fix:` under Fixed.
2. **Automatic check.** Code changes need tests, and `make test` must pass. Changes over 30 lines need a linked open issue (`Closes #<number>`), and a PR can have at most 800 changed lines. If something is missing, a comment tells you what to fix.
3. **Review.** Claude reviews each PR automatically. Code PRs also get a security review and are tested in a sandbox. The review then merges the PR or asks for changes, and a small problem may become a follow-up issue instead. A PR with no new commit 14 days after a change request is closed, and you can reopen it. PRs that change CI, agent settings, npm or Python dependencies, vendored code or build files can't be merged this way, and a comment says so. The same goes for anything the security review doesn't clear.
4. **Release.** A merge that changes what users install becomes a new version within about two hours, with a GitHub Release and, if the project has one, its npm package. Docs and CI changes wait for the next release.

## AI disclosure

This project was largely generated with Claude Code and reviewed by its maintainer.

## About me

I'm Giulliano Macedo, and I build developer tools at GoTech Solutions. Follow along or get in touch:

- GitHub: [GillMacedo](https://github.com/GillMacedo)
- LinkedIn: [giulliano](https://www.linkedin.com/in/giulliano/)
- X: [@giumacedo](https://x.com/giumacedo)

If `waitedon` saved you some prompts, a star helps others find it.

---

Built by [Giulliano Macedo](https://github.com/GillMacedo), GoTech Solutions · [LinkedIn](https://www.linkedin.com/in/giulliano/) · [X](https://x.com/giumacedo)
