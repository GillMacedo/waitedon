# waitedon

Claude Code skill and Go CLI that reads a Go execution trace (`go test -trace`, `runtime/trace`, `/debug/pprof/trace`, `trace.FlightRecorder`) and prints where the program's goroutines waited: lock, channel, network, syscall and sleep waits by call site, CPU starvation, stop-the-world pauses, GC mark assists and slow `runtime/trace` tasks.

## Architecture
`plugin/scripts` is `package main`: `load.go` checks the file and runs the parser, `analyze.go` turns state transitions into per-goroutine timelines, names wait kinds and sites, `report.go` adds them up, `findings.go` has the WO codes and thresholds, `main.go` has flags, text output and exit codes. `plugin/scripts/internal/{trace,tracev2,version}` is a copy of the Go toolchain's `internal/trace` parser from Go 1.27.4 (BSD license in `GO_LICENSE`, changes listed in `NOTICE.md`). Keep changes there to the ones `NOTICE.md` lists. `plugin/scripts/run.sh` builds the tool from the plugin folder, which has no go.mod. See `docs/architecture.md`.

`examples/` holds programs that write the example traces and the traces themselves. `tests/testdata` holds traces from Go 1.22 to 1.27, real standard library test runs and crashed runs; `tests/testdata/NOTICE.md` says how each was made.

## Commands
- `make test`: gofmt, vet, unit tests and integration tests in `tests/`, with `-race`
- `make lint`: plugin and marketplace validation (needs Claude Code)
- `make demo`: run the examples
- `make traces`: record the example traces again (numbers change with the machine, so the README examples must be updated)

## Conventions
- Standard library only. Never run, build or connect to the program being looked at.
- Input that can't be trusted (empty, garbage, cut off, a failed command's output, a parse error, nothing of the program ran) exits 3 with nothing on stdout. Never print a result from part of a trace.
- Each finding has a stable `WOnnn` code. Don't reuse codes. Thresholds live in `findings.go` and the README table; change both.
- A claim about what the runtime or the trace format does must come from Go's source or docs, linked in the pull request.
- Output is deterministic: sort everything, with tie-breakers.
- Tests must not assume the machine they run on. Use the committed traces, never traces recorded during the test.

## Do and don't
- Do add a test for what a change reports and for what it must not report, and keep `TestEveryCut`, `TestCrashedRuns` and `TestBrokenInputs` passing.
- Do keep `TestMatchesGoToolTrace` in line with `go tool trace -pprof=sync` when wait accounting changes.
- Don't edit the README's example output by hand. Run the command and paste.

## Definition of done
`make test`, `make lint` and `make demo` pass, and `README.md`, `ROADMAP.md` and `CHANGELOG.md` are updated when relevant.
