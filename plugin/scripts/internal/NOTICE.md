# Copied Go source

`trace`, `tracev2` and `version` are copied from `src/internal/trace` of Go 1.27.4 (`trace/*.go` except tests and `tracev1.go`, `tracev2/{doc,events,spec}.go`, `version/version.go`). They are covered by the Go license in `GO_LICENSE`.

Changes from upstream, each marked `waitedon:` in a comment where it matters:

- Import paths point at this folder.
- `Stack.Frames` returns a slice instead of an `iter.Seq`, so the code builds with Go 1.22. Its callers use the slice.
- The reader for the Go 1.21 and older formats (`tracev1.go` and the `internal/tracev1` package) is removed. `NewReader` returns an error for those versions.
- `readGeneration` (Go 1.26 format) refuses a generation that has any batch but no EndOfGeneration marker.
- `readGenerationWithSpill` (Go 1.22 to 1.25 formats) refuses a generation with no event batches.

The last two are explained in `docs/decisions/0003-stricter-parser.md`.
