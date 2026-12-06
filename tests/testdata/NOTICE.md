# Test traces

Unless noted below, traces were recorded on 2026-12-05 on linux/arm64, in a container with a 4 CPU limit, and with `-trimpath` so file paths are module-relative.

- `go1.22/lockwait.out`, `go1.24/lockwait.out`, `go1.25/lockwait.out`: `examples/lockwait` recorded with Go 1.22.12, 1.24.0 and 1.25.0 (`GOTOOLCHAIN=go1.X go run -trimpath ./examples/lockwait -o FILE`). The Go 1.27.4 recording is `examples/lockwait/trace.out`.
- `go1.22/long.out`, `go1.27/long.out`: `examples/lockwait -fixed -clients 2 -d 2500ms` with Go 1.22.12 and 1.27.4, so the traces have several generations.
- `go1.22/panic.out`, `go1.25/panic.out`, `go1.27/panic.out` and their `panic.log`: `CRASH=panic go test -trimpath -trace=FILE .` on the test in `crash_test.go.txt` (renamed so Go doesn't compile it here), with Go 1.22.12, 1.25.0 and 1.27.4. The test contends a mutex for 1.5s and panics, so `trace.Stop` never runs. The `.log` files are the `go test` output of those runs.
- `go1.27/nothing-ran.out`: the program in `nothing-ran.go.txt`, which calls `trace.Start` and `trace.Stop` right away, run with Go 1.27.4.
- `real/sync.out`: `go test -trimpath -trace=FILE -run 'TestMutex|TestRWMutex' sync` with Go 1.27.4, a trace of the Go standard library's own tests.
- `real/json.out`: `go test -trimpath -trace=FILE encoding/json` with Go 1.27.4.
- `flightrecorder.out`: recorded on 2026-12-06 on linux/amd64 (WSL), using Go 1.27.4 and `go run -trimpath ./examples/flightrecorder -o tests/testdata/flightrecorder.out`. The example records four completed `flight-request` tasks, each waiting on a channel for a 30ms sleeper, then calls `FlightRecorder.WriteTo` before stopping the recorder. This is synthetic example data, with module-relative paths and no application or customer data.

The traces hold function names and file paths from these programs and from the Go standard library, which is covered by the Go license (`plugin/scripts/internal/GO_LICENSE`).
