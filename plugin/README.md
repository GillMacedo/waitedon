# waitedon plugin

This plugin adds the `reading-go-execution-traces` skill. It reads a Go execution trace from `go test -trace`, `runtime/trace`, `/debug/pprof/trace` or a `trace.FlightRecorder` and prints where the program's goroutines waited: lock, channel, network, syscall and sleep waits by call site, CPU starvation, stop-the-world pauses, GC mark assists and the slowest `runtime/trace` tasks. It only reads the file.

It needs Go 1.22 or newer: `scripts/run.sh` builds the tool from the bundled source each time it runs. See the repository README for usage, findings and limits.

Install it from this repository's marketplace:

    claude plugin marketplace add GillMacedo/waitedon
    claude plugin install waitedon@waitedon-marketplace
