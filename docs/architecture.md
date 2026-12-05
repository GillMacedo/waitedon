# Architecture

`waitedon` is one Go program with no dependencies. The plugin ships its source, and `plugin/scripts/run.sh` builds it with the user's Go toolchain each time it runs.

## Flow

1. **Check the file** (`load.go`). It must exist, be a file, not be empty, and start with the `go 1.N trace` header. Text gets a specific message, including when it starts like the output of `go build`, `go test`, a panic, `curl` or the pprof endpoint. gzip data is named as a likely pprof profile.
2. **Parse** (`load.go`, `internal/trace`). Every event goes through the copied Go parser. Any error refuses the whole file: a trace that is corrupt or cut off in the middle can't say where the time went.
3. **Build timelines** (`analyze.go`). Each goroutine state transition closes the goroutine's current segment and opens the next one: running, runnable, waiting or in a syscall. A waiting segment gets a kind (the runtime's block reason, or for `sync` the call it blocked in) and a site (the first frame outside the runtime and the standard library's blocking calls, plus two callers). The tracer drops the runtime's park frames, so the leaf frame of a `sync` wait is the call itself. Ranges give stop-the-world pauses, GC cycles and mark assists. The parser's own `Summarizer` collects tasks.
4. **Add up** (`report.go`). Only the program's goroutines count: not the runtime's (entry function in `runtime.`, except `runtime.main`) and not the tracer's (`runtime/trace.`). Waits that ended are grouped by kind and site; waits still open at the end are kept apart. Runnable time is split by whether every P was running something, from the intervals when the number of running goroutines reached GOMAXPROCS. Mark assist time is the overlap of assist ranges with running segments. For each task name, the slowest task's goroutines are clipped to its start and end.
5. **Findings** (`findings.go`). Five checks with named thresholds.
6. **Print** (`main.go`). Text or JSON, then the exit code.

## Exit codes

0 no findings, 1 findings, 2 bad options, 3 the input can't be trusted (nothing on stdout).

## The copied parser

`plugin/scripts/internal/{trace,tracev2,version}` comes from `src/internal/trace` in Go 1.27.4. Go doesn't export it; `golang.org/x/exp/trace` is generated from the same source but needs a newer Go than 1.22. The copy reads every format from Go 1.22 on. `NOTICE.md` lists the changes: Go 1.22 compatibility, the old-format reader removed, and two stricter checks for cut-off generations (see `docs/decisions/0003-stricter-parser.md`).
