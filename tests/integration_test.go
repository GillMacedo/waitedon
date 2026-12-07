// Package tests builds waitedon and runs it on the example traces, on
// traces from Go 1.22 to 1.27, on traces of real Go test runs, and on
// broken, cut and crashed-run input.
package tests

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var bin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "waitedon-test")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	name := "waitedon"
	if os.PathSeparator == '\\' {
		name += ".exe"
	}
	bin = filepath.Join(dir, name)
	cmd := exec.Command("go", "build", "-o", bin, "./plugin/scripts")
	cmd.Dir = ".."
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "go build: %v\n%s", err, out)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// waitedon runs the binary from the repository root and returns stdout,
// stderr and the exit code.
func waitedon(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = ".."
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run %v: %v", args, err)
		}
		code = ee.ExitCode()
	}
	return out.String(), errb.String(), code
}

type report struct {
	DurationNs int64 `json:"durationNs"`
	Format     string
	WaitSites  []site `json:"waitSites"`
	Stuck      []site `json:"stillWaitingAtEnd"`
	Tasks      []struct {
		Name  string
		Count int
	}
	Regions []struct {
		Name    string
		Count   int
		P50Ns   int64 `json:"p50Ns"`
		P90Ns   int64 `json:"p90Ns"`
		MaxNs   int64 `json:"maxNs"`
		Slowest *struct {
			Goroutine  uint64 `json:"goroutine"`
			DurationNs int64  `json:"durationNs"`
		}
	}
	Findings []struct {
		Code string
	}
}

type site struct {
	Kind    string
	TotalNs int64 `json:"totalNs"`
	Frames  []struct{ Func string }
}

func jsonReport(t *testing.T, path string) report {
	t.Helper()
	out, errs, code := waitedon(t, "--format", "json", "--fail-on", "never", path)
	if code != 0 {
		t.Fatalf("%s: exit %d: %s", path, code, errs)
	}
	var r report
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return r
}

func codes(r report) string {
	var cs []string
	for _, f := range r.Findings {
		cs = append(cs, f.Code)
	}
	return strings.Join(cs, ",")
}

// lockWaitMs adds up the lock waits, rounded to 0.01ms like pprof prints.
func lockWaitMs(r report) string {
	var ns int64
	for _, s := range append(append([]site{}, r.WaitSites...), r.Stuck...) {
		switch s.Kind {
		case "Mutex.Lock", "RWMutex.Lock", "RWMutex.RLock":
			ns += s.TotalNs
		}
	}
	return fmt.Sprintf("%.2fms", float64(ns)/1e6)
}

func TestExamples(t *testing.T) {
	cases := []struct {
		path, codes string
	}{
		{"examples/lockwait/trace.out", "WO101"},
		{"examples/lockwait/fixed.out", ""},
		{"examples/starved/trace.out", "WO102"},
		{"examples/allocs/trace.out", "WO104"},
	}
	for _, c := range cases {
		out, errs, code := waitedon(t, c.path)
		want := 0
		if c.codes != "" {
			want = 1
		}
		if code != want {
			t.Errorf("%s: exit %d, want %d\n%s%s", c.path, code, want, out, errs)
		}
		if got := codes(jsonReport(t, c.path)); got != c.codes {
			t.Errorf("%s: findings %q, want %q", c.path, got, c.codes)
		}
		// --fail-on never prints the same report and exits 0.
		out2, _, code2 := waitedon(t, "--fail-on", "never", c.path)
		if code2 != 0 || out2 != out {
			t.Errorf("%s --fail-on never: exit %d, same output %v", c.path, code2, out2 == out)
		}
		if c.codes == "" && !strings.Contains(out, "Result: no findings.") {
			t.Errorf("%s: no clean result line:\n%s", c.path, out)
		}
		if c.codes != "" && strings.Contains(out, "Result: no findings") {
			t.Errorf("%s: clean result line with findings:\n%s", c.path, out)
		}
	}
}

func TestLockSiteAndTasks(t *testing.T) {
	r := jsonReport(t, "examples/lockwait/trace.out")
	top := r.WaitSites[0]
	if top.Kind != "Mutex.Lock" || top.Frames[0].Func != "main.(*cache).get" {
		t.Errorf("top wait site = %s at %+v", top.Kind, top.Frames)
	}
	if len(r.Tasks) != 1 || r.Tasks[0].Name != "request" || r.Tasks[0].Count == 0 {
		t.Errorf("tasks = %+v", r.Tasks)
	}
	// The fix moves the work out of the lock: almost no lock wait is left.
	fixed := jsonReport(t, "examples/lockwait/fixed.out")
	for _, s := range fixed.WaitSites {
		if s.Kind == "Mutex.Lock" && s.TotalNs > top.TotalNs/20 {
			t.Errorf("fixed example still waits %dns on a lock at %+v", s.TotalNs, s.Frames)
		}
	}
}

// TestRegions checks that trace.WithRegion regions are summarized by name, and that a trace
// without regions does not print the section at all.
func TestRegions(t *testing.T) {
	path := "examples/lockwait/trace.out"
	r := jsonReport(t, path)
	var lookup *struct {
		Name    string
		Count   int
		P50Ns   int64 `json:"p50Ns"`
		P90Ns   int64 `json:"p90Ns"`
		MaxNs   int64 `json:"maxNs"`
		Slowest *struct {
			Goroutine  uint64 `json:"goroutine"`
			DurationNs int64  `json:"durationNs"`
		}
	}
	for i := range r.Regions {
		if r.Regions[i].Name == "lookup" {
			lookup = &r.Regions[i]
		}
	}
	if lookup == nil {
		t.Fatalf("no lookup region in %s: %+v", path, r.Regions)
	}
	if lookup.Count == 0 {
		t.Errorf("lookup count = 0")
	}
	if !(lookup.P50Ns <= lookup.P90Ns && lookup.P90Ns <= lookup.MaxNs) {
		t.Errorf("lookup percentiles out of order: p50 %d, p90 %d, max %d", lookup.P50Ns, lookup.P90Ns, lookup.MaxNs)
	}
	if lookup.Slowest == nil || lookup.Slowest.DurationNs != lookup.MaxNs {
		t.Errorf("slowest region = %+v, max = %d", lookup.Slowest, lookup.MaxNs)
	}

	text, _, code := waitedon(t, "--fail-on", "never", path)
	if code != 0 {
		t.Fatalf("text run: exit %d", code)
	}
	if !strings.Contains(text, "Regions (runtime/trace.WithRegion)") || !strings.Contains(text, "lookup: ") {
		t.Errorf("text output has no regions section:\n%s", text)
	}

	// The starved example uses no regions, so the section stays out of its report.
	starved := jsonReport(t, "examples/starved/trace.out")
	if len(starved.Regions) != 0 {
		t.Errorf("starved regions = %+v, want none", starved.Regions)
	}
	out, _, _ := waitedon(t, "--fail-on", "never", "examples/starved/trace.out")
	if strings.Contains(out, "Regions (runtime/trace.WithRegion)") {
		t.Errorf("starved output has a regions section:\n%s", out)
	}
}

// TestMatchesGoToolTrace compares lock wait totals with what
// `go tool trace -pprof=sync FILE | go tool pprof -top` printed for the same
// files with Go 1.27.4 (the flat values of sync.(*Mutex).Lock,
// sync.(*RWMutex).Lock and sync.(*RWMutex).RLock, added up).
func TestMatchesGoToolTrace(t *testing.T) {
	for path, want := range map[string]string{
		"tests/testdata/go1.22/lockwait.out": "1775.12ms",
		"tests/testdata/go1.24/lockwait.out": "1774.58ms",
		"tests/testdata/go1.25/lockwait.out": "1782.24ms",
		"examples/lockwait/trace.out":        "1774.93ms",
		"tests/testdata/real/sync.out":       "45.13ms",
	} {
		r := jsonReport(t, path)
		if got := lockWaitMs(r); got != want {
			t.Errorf("%s: lock wait %s, go tool trace says %s", path, got, want)
		}
	}
}

func TestEveryTraceFormat(t *testing.T) {
	for path, format := range map[string]string{
		"tests/testdata/go1.22/lockwait.out": "go 1.22",
		"tests/testdata/go1.24/lockwait.out": "go 1.23",
		"tests/testdata/go1.25/lockwait.out": "go 1.25",
		"examples/lockwait/trace.out":        "go 1.26",
	} {
		out, _, code := waitedon(t, path)
		if code != 1 || !strings.Contains(out, format+" trace format") || !strings.Contains(out, "WARN WO101 Lock contention") {
			t.Errorf("%s: exit %d\n%s", path, code, out)
		}
	}
}

func TestRealTestRuns(t *testing.T) {
	// The standard library's sync tests: TestMutexFairness makes goroutines
	// fight over one Mutex on purpose.
	out, _, code := waitedon(t, "tests/testdata/real/sync.out")
	if code != 1 || !strings.Contains(out, "WO101 Lock contention") || !strings.Contains(out, "sync_test.TestMutexFairness.func2") {
		t.Errorf("sync: exit %d\n%s", code, out)
	}
	// encoding/json's tests: CPU-bound, nothing to report.
	out, _, code = waitedon(t, "tests/testdata/real/json.out")
	if code != 0 || !strings.Contains(out, "Result: no findings.") {
		t.Errorf("json: exit %d\n%s", code, out)
	}
}

// batchEnds walks the batches of a Go 1.22+ trace and returns the offset
// after each batch and whether it ends a generation, which is when the next
// batch belongs to a later generation (Go 1.22 to 1.25) or the batch is an
// EndOfGeneration marker (Go 1.26+).
func batchEnds(t *testing.T, data []byte) (ends []int, genEnd []bool) {
	t.Helper()
	const (
		evEventBatch        = 1
		evExperimentalBatch = 49
		evEndOfGeneration   = 52
	)
	pos := bytes.IndexByte(data, 0) + 3
	if pos < 3 {
		t.Fatal("no header")
	}
	var gens []uint64
	for pos < len(data) {
		typ := data[pos]
		pos++
		if typ == evEndOfGeneration {
			ends = append(ends, pos)
			gens = append(gens, 0)
			continue
		}
		if typ == evExperimentalBatch {
			pos++
		} else if typ != evEventBatch {
			t.Fatalf("unexpected batch type %d at %d", typ, pos-1)
		}
		var vals [4]uint64
		for i := range vals {
			v, n := binary.Uvarint(data[pos:])
			if n <= 0 {
				t.Fatalf("bad varint at %d", pos)
			}
			vals[i] = v
			pos += n
		}
		pos += int(vals[3])
		ends = append(ends, pos)
		gens = append(gens, vals[0])
	}
	genEnd = make([]bool, len(ends))
	for i := range ends {
		switch {
		case gens[i] == 0:
			genEnd[i] = true
		case i+1 < len(ends) && gens[i+1] != 0 && gens[i+1] != gens[i]:
			genEnd[i] = true
		}
	}
	return ends, genEnd
}

var durationRe = regexp.MustCompile(`trace format, ([0-9.]+(?:ms|s|µs)),`)

// TestEveryCut cuts real traces at hundreds of points and at every batch
// boundary. A cut must exit 3 with nothing on stdout, with and without
// --fail-on never. The one exception is a cut exactly between two
// generations, which is a valid, shorter trace: it must print the note
// about cut traces, and --expect-duration with the real length must refuse
// it.
func TestEveryCut(t *testing.T) {
	files := []string{
		"tests/testdata/go1.22/lockwait.out",
		"tests/testdata/go1.24/lockwait.out",
		"tests/testdata/go1.25/lockwait.out",
		"examples/lockwait/trace.out",
		"examples/lockwait/fixed.out",
		"examples/starved/trace.out",
		"examples/allocs/trace.out",
		"tests/testdata/real/sync.out",
		"tests/testdata/go1.22/long.out",
		"tests/testdata/go1.27/long.out",
	}
	if testing.Short() {
		files = files[3:4]
	}
	dir := t.TempDir()
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join("..", f))
		if err != nil {
			t.Fatal(err)
		}
		full, _, _ := waitedon(t, "--fail-on", "never", f)
		m := durationRe.FindStringSubmatch(full)
		if m == nil {
			t.Fatalf("%s: no duration in\n%s", f, full)
		}
		fullDur := m[1]

		ends, genEnd := batchEnds(t, data)
		if ends[len(ends)-1] != len(data) {
			t.Fatalf("%s: batches end at %d, file is %d bytes", f, ends[len(ends)-1], len(data))
		}
		boundary := map[int]bool{}
		cuts := map[int]bool{}
		for i, e := range ends {
			if e < len(data) {
				cuts[e] = true
				if genEnd[i] {
					boundary[e] = true
				}
			}
		}
		step := len(data)/150 + 1
		for n := 0; n < len(data); n += step {
			cuts[n] = true
		}
		for _, n := range []int{1, 15, 16, 17, len(data) - 1} {
			cuts[n] = true
		}
		if len(boundary) == 0 && strings.Contains(f, "long") {
			t.Errorf("%s: expected generation boundaries", f)
		}
		for n := range cuts {
			p := filepath.Join(dir, "cut.out")
			if err := os.WriteFile(p, data[:n], 0o644); err != nil {
				t.Fatal(err)
			}
			if boundary[n] {
				out, _, code := waitedon(t, "--fail-on", "never", p)
				if code != 0 || !strings.Contains(out, "A file cut exactly between two of them") {
					t.Errorf("%s cut at generation boundary %d: exit %d, no note:\n%s", f, n, code, out)
				}
				out, _, code = waitedon(t, "--expect-duration", fullDur, p)
				if code != 3 || out != "" {
					t.Errorf("%s cut at generation boundary %d with --expect-duration %s: exit %d\n%s", f, n, fullDur, code, out)
				}
				continue
			}
			for _, failOn := range []string{"warn", "never"} {
				out, _, code := waitedon(t, "--fail-on", failOn, p)
				if code != 3 || out != "" {
					t.Errorf("%s cut at %d of %d (--fail-on %s): exit %d\n%s", f, n, len(data), failOn, code, out)
				}
			}
		}
	}
}

// TestCrashedRuns uses traces from `go test -trace` runs whose test
// panicked after 1.5s, so trace.Stop never ran.
func TestCrashedRuns(t *testing.T) {
	for _, f := range []string{"tests/testdata/go1.25/panic.out", "tests/testdata/go1.27/panic.out"} {
		for _, failOn := range []string{"warn", "never"} {
			out, errs, code := waitedon(t, "--fail-on", failOn, f)
			if code != 3 || out != "" || !strings.Contains(errs, "truncated") {
				t.Errorf("%s: exit %d\n%s%s", f, code, out, errs)
			}
		}
	}
	// Go 1.22 wrote only the first, complete generation before the crash,
	// so the file is a valid 1s trace. It gets the note, and
	// --expect-duration refuses it.
	f := "tests/testdata/go1.22/panic.out"
	out, _, code := waitedon(t, "--fail-on", "never", f)
	if code != 0 || !strings.Contains(out, "A file cut exactly between two of them") {
		t.Errorf("%s: exit %d\n%s", f, code, out)
	}
	out, _, code = waitedon(t, "--expect-duration", "1.5s", f)
	if code != 3 || out != "" {
		t.Errorf("%s --expect-duration 1.5s: exit %d\n%s", f, code, out)
	}
	// The go test output of those runs, passed in place of a trace.
	for _, f := range []string{"tests/testdata/go1.22/panic.log", "tests/testdata/go1.27/panic.log"} {
		out, errs, code := waitedon(t, "--fail-on", "never", f)
		if code != 3 || out != "" || !strings.Contains(errs, "failed command") {
			t.Errorf("%s: exit %d\n%s%s", f, code, out, errs)
		}
	}
}

func TestBrokenInputs(t *testing.T) {
	dir := t.TempDir()
	rnd := make([]byte, 50_000)
	rand.New(rand.NewSource(3)).Read(rnd)
	real, err := os.ReadFile("../examples/lockwait/trace.out")
	if err != nil {
		t.Fatal(err)
	}
	flipped := append([]byte(nil), real...)
	for i := 64; i < len(flipped); i += 997 {
		flipped[i] ^= 0xff
	}
	inputs := map[string][]byte{
		"empty":                     nil,
		"random":                    rnd,
		"go build output":           []byte("# github.com/acme/api\n./main.go:12:5: undefined: handler\n"),
		"go test output":            []byte("--- FAIL: TestCheckout (0.01s)\n    checkout_test.go:40: got 2, want 3\nFAIL\nFAIL\tgithub.com/acme/api\t0.02s\nFAIL\n"),
		"go vet output":             []byte("go: updates to go.mod needed; to update it:\n\tgo mod tidy\n"),
		"pprof error page":          []byte("Could not enable tracing: tracing is already enabled\n"),
		"curl error":                []byte("curl: (7) Failed to connect to localhost port 6060\n"),
		"trace with bytes flipped":  flipped,
		"trace twice":               append(append([]byte(nil), real...), real...),
		"header only":               real[:16],
		"real trace, random middle": append(append(append([]byte(nil), real[:len(real)/2]...), rnd[:1000]...), real[len(real)/2:]...),
	}
	for name, data := range inputs {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "_"))
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		for _, failOn := range []string{"warn", "never"} {
			out, errs, code := waitedon(t, "--fail-on", failOn, p)
			if code != 3 || out != "" {
				t.Errorf("%s (--fail-on %s): exit %d\nstdout: %s\nstderr: %s", name, failOn, code, out, errs)
			}
		}
	}
}

// TestNothingRan uses a trace from a program that called trace.Start and
// trace.Stop right away: a valid trace in which no goroutine of the program
// ran, so there is nothing to report on.
func TestNothingRan(t *testing.T) {
	for _, failOn := range []string{"warn", "never"} {
		out, errs, code := waitedon(t, "--fail-on", failOn, "tests/testdata/go1.27/nothing-ran.out")
		if code != 3 || out != "" || !strings.Contains(errs, "nothing to analyze") {
			t.Errorf("exit %d\n%s%s", code, out, errs)
		}
	}
}

func TestExpectDuration(t *testing.T) {
	if _, _, code := waitedon(t, "--expect-duration", "300ms", "examples/lockwait/fixed.out"); code != 0 {
		t.Errorf("300ms expected, 304ms traced: exit %d", code)
	}
	if out, _, code := waitedon(t, "--expect-duration", "1s", "examples/lockwait/fixed.out"); code != 3 || out != "" {
		t.Errorf("1s expected, 304ms traced: exit %d\n%s", code, out)
	}
}
