# 0003: A stricter parser than upstream

**Decision:** the copied parser refuses two kinds of cut-off generation that the upstream parser accepts:

1. Go 1.26 format: a generation with any batch but no EndOfGeneration marker. Upstream only refused a missing marker when event batches were left over, so a file that ended after the frequency, string or stack batches of a new generation read as complete.
2. Go 1.22 to 1.25 formats: a generation with no event batches. The runtime starts every generation with status events, so a generation without them is the beginning of one that was cut off, such as its frequency batch alone.

**Why:** traces of `go test -trace` runs that panicked after 1.5 seconds (`tests/testdata/go1.25/panic.out` and `go1.27/panic.out`) parse without an error in `go tool trace -d=parsed` from Go 1.27.4, and the unmodified copy printed findings from them. With these checks both exit 3. Every committed trace still parses.

**Limit:** a file cut exactly between two generations is a valid trace in every format, and can't be told apart from a complete one. The output says so for traces that could be one (950ms or longer, or more than one generation), and `--expect-duration` refuses a trace shorter than the capture.
