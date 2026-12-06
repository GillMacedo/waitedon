package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GillMacedo/waitedon/plugin/scripts/internal/trace"
)

func frames(fns ...string) []trace.StackFrame {
	var out []trace.StackFrame
	for i, fn := range fns {
		out = append(out, trace.StackFrame{Func: fn, File: "x.go", Line: uint64(i + 1)})
	}
	return out
}

func TestWaitKind(t *testing.T) {
	cases := []struct {
		reason string
		frames []trace.StackFrame
		want   string
	}{
		// Stacks as the Go 1.22 to 1.27 tracers record them: park frames dropped.
		{"sync", frames("sync.(*Mutex).Lock", "main.(*cache).get"), "Mutex.Lock"},
		{"sync", frames("sync.(*RWMutex).RLock", "main.read"), "RWMutex.RLock"},
		// The writer lock first waits on the RWMutex's internal Mutex.
		{"sync", frames("sync.(*Mutex).Lock", "sync.(*RWMutex).Lock", "main.write"), "RWMutex.Lock"},
		{"sync", frames("sync.(*RWMutex).Lock", "main.write"), "RWMutex.Lock"},
		{"sync", frames("sync.(*WaitGroup).Wait", "main.main"), "WaitGroup.Wait"},
		// A Mutex inside sync.Pool is still a Mutex wait, not a Pool.Get.
		{"sync", frames("sync.(*Mutex).Lock", "sync.(*Pool).pinSlow", "sync.(*Pool).pin", "sync.(*Pool).Get", "fmt.newPrinter"), "Mutex.Lock"},
		// Go 1.24+ implements Mutex in internal/sync.
		{"sync", frames("internal/sync.(*Mutex).lockSlow", "internal/sync.(*Mutex).Lock", "sync.(*Mutex).Lock", "main.f"), "Mutex.Lock"},
		// Park frames and the runtime bridge, in case a Go version keeps them.
		{"sync", frames("runtime.gopark", "runtime.semacquire1", "sync.runtime_SemacquireMutex", "sync.(*Mutex).lockSlow", "sync.(*Mutex).Lock", "main.f"), "Mutex.Lock"},
		{"sync", frames("runtime.gcStart", "runtime.mallocgc", "main.work"), "GC start (runtime.gcStart)"},
		{"sync", frames("runtime.gcMarkDone", "runtime.gcAssistAlloc", "main.work"), "GC mark termination (runtime.gcMarkDone)"},
		{"sync", frames("internal/poll.(*FD).Close", "os.(*File).Close"), "runtime semaphore (internal/poll.(*FD).Close)"},
		{"sync", nil, "sync"},
		{"sync.(*Cond).Wait", frames("sync.(*Cond).Wait", "main.f"), "Cond.Wait"},
		{"sync.(*Cond).Wait", nil, "Cond.Wait"},
		{"chan receive", frames("main.worker"), "chan receive"},
		{"", frames("main.f"), "unspecified"},
	}
	for _, c := range cases {
		if got := waitKind(c.reason, c.frames); got != c.want {
			t.Errorf("waitKind(%q, %v) = %q, want %q", c.reason, c.frames, got, c.want)
		}
	}
}

func TestIsLockKind(t *testing.T) {
	for _, k := range []string{"Mutex.Lock", "RWMutex.Lock", "RWMutex.RLock"} {
		if !isLockKind(k) {
			t.Errorf("%s should be a lock", k)
		}
	}
	for _, k := range []string{"WaitGroup.Wait", "Cond.Wait", "chan receive", "GC start (runtime.gcStart)", "Once.Do"} {
		if isLockKind(k) {
			t.Errorf("%s should not be a lock", k)
		}
	}
}

func TestIsGCKind(t *testing.T) {
	for k, want := range map[string]bool{
		"GC start (runtime.gcStart)":                    true,
		"GC mark termination (runtime.gcMarkDone)":      true,
		"GC mark assist wait for work":                  true,
		"wait until GC ends":                            true,
		"Mutex.Lock":                                    false,
		"runtime semaphore (internal/poll.(*FD).Close)": false,
	} {
		if isGCKind(k) != want {
			t.Errorf("isGCKind(%q) != %v", k, want)
		}
	}
}

func TestSiteSkipsRuntimeAndStdlibFrames(t *testing.T) {
	a := newAnalyzer()
	id := a.site(frames("internal/poll.(*FD).Read", "net.(*conn).Read", "bufio.(*Reader).fill", "main.readLoop", "main.serve", "main.main", "runtime.main"))
	got := a.sites[id].frames
	if len(got) != 3 || got[0].Func != "main.readLoop" || got[2].Func != "main.main" {
		t.Fatalf("site = %+v", got)
	}
	// The same stack gets the same site.
	if again := a.site(frames("internal/poll.(*FD).Read", "net.(*conn).Read", "bufio.(*Reader).fill", "main.readLoop", "main.serve", "main.main")); again != id {
		t.Errorf("same frames got site %d and %d", id, again)
	}
	// A stack of runtime frames only names its leaf.
	rid := a.site(frames("runtime.gcBgMarkWorker"))
	if a.sites[rid].frames[0].Func != "runtime.gcBgMarkWorker" {
		t.Errorf("runtime-only site = %+v", a.sites[rid].frames)
	}
	if a.site(nil) != -1 {
		t.Error("no frames should have no site")
	}
}

func TestUserGoroutine(t *testing.T) {
	for name, want := range map[string]bool{
		"main.main.func1":           true,
		"runtime.main":              true,
		"testing.tRunner":           true,
		"runtime.gcBgMarkWorker":    false,
		"runtime/trace.Start.func1": false,
		"":                          false,
	} {
		if got := userGoroutine(&gstate{name: name}); got != want {
			t.Errorf("userGoroutine(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestDur(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                         "0",
		500:                       "500ns",
		1500:                      "1.5µs",
		76_900:                    "76.9µs",
		1_000_000:                 "1ms",
		304_123_456:               "304ms",
		1_776_000_000:             "1.78s",
		12*time.Second + 34e7:     "12.3s",
		125*time.Second + 6e8:     "126s",
		time.Duration(-5):         "0",
		10_000_000 - 1:            "10ms",
		999*time.Microsecond + 99: "999µs",
	} {
		if got := dur(d); got != want {
			t.Errorf("dur(%d) = %q, want %q", d, got, want)
		}
	}
}

func TestPercentile(t *testing.T) {
	var ds []time.Duration
	for i := 1; i <= 100; i++ {
		ds = append(ds, time.Duration(i))
	}
	if p := percentile(ds, 0.99); p != 99 {
		t.Errorf("p99 = %d", p)
	}
	if p := percentile(ds, 0.5); p != 50 {
		t.Errorf("p50 = %d", p)
	}
	if p := percentile(nil, 0.99); p != 0 {
		t.Errorf("p99 of nothing = %d", p)
	}
	if p := percentile([]time.Duration{7}, 0.99); p != 7 {
		t.Errorf("p99 of one = %d", p)
	}
}

func TestIntervalsOverlap(t *testing.T) {
	iv := intervals{start: []trace.Time{10, 30}, end: []trace.Time{20, 40}}
	for _, c := range []struct {
		lo, hi trace.Time
		want   time.Duration
	}{
		{0, 5, 0}, {0, 15, 5}, {12, 18, 6}, {15, 35, 10}, {0, 100, 20}, {20, 30, 0}, {40, 50, 0}, {35, 35, 0},
	} {
		if got := iv.overlap(c.lo, c.hi); got != c.want {
			t.Errorf("overlap(%d, %d) = %d, want %d", c.lo, c.hi, got, c.want)
		}
	}
	if (intervals{}).overlap(0, 10) != 0 {
		t.Error("empty intervals overlap")
	}
}

func TestBusyIntervals(t *testing.T) {
	a := newAnalyzer()
	// Two goroutines running at [0,10) and [5,20) on 2 Ps: both Ps busy in [5,10).
	a.gs[1] = &gstate{id: 1, segs: []segment{{start: 0, end: 10, st: stRunning}}}
	a.gs[2] = &gstate{id: 2, segs: []segment{{start: 5, end: 20, st: stRunning}, {start: 20, end: 30, st: stRunnable}}}
	iv := a.busyIntervals(2)
	if len(iv.start) != 1 || iv.start[0] != 5 || iv.end[0] != 10 {
		t.Fatalf("busy = %+v", iv)
	}
	if iv := a.busyIntervals(3); len(iv.start) != 0 {
		t.Fatalf("3 Ps were never all busy: %+v", iv)
	}
	if iv := a.busyIntervals(0); len(iv.start) != 0 {
		t.Fatalf("0 Ps: %+v", iv)
	}
}

func TestCheckHeader(t *testing.T) {
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write([]byte("profile"))
	zw.Close()
	rnd := make([]byte, 4096)
	rand.New(rand.NewSource(1)).Read(rnd)
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"go build failure", []byte("# example.com/app\n./main.go:3:2: undefined: x\n"), "failed command"},
		{"go command error", []byte("go: cannot find main module\n"), "failed command"},
		{"test failure", []byte("--- FAIL: TestX (0.00s)\nFAIL\n"), "failed command"},
		{"panic", []byte("panic: runtime error: index out of range\n\ngoroutine 1 [running]:\n"), "failed command"},
		{"pprof endpoint error", []byte("Could not enable tracing: tracing is already enabled\n"), "failed command"},
		{"html", []byte("<!DOCTYPE html><html>404</html>"), "failed command"},
		{"other text", []byte("hello world\n"), "is text"},
		{"gzip", gz.Bytes(), "gzip"},
		{"random", rnd, "not a Go execution trace"},
		{"header without trace", []byte("go 1.26 tracf\x00\x00\x00"), ""},
		{"header prefix only", []byte("go 1."), ""},
	}
	for _, c := range cases {
		err := checkHeader(c.data)
		if err == nil {
			t.Errorf("%s: accepted", c.name)
			continue
		}
		if c.want != "" && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want it to mention %q", c.name, err, c.want)
		}
	}
	if err := checkHeader([]byte("go 1.26 trace\x00\x00\x00rest")); err != nil {
		t.Errorf("valid header refused: %v", err)
	}
}

// runFile runs waitedon on data and returns stdout, stderr and the exit code.
func runFile(t *testing.T, data []byte, args ...string) (string, string, int) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "trace.out")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := run(append(args, p), &out, &errb)
	return out.String(), errb.String(), code
}

func TestRefusedInputsExit3WithNoResult(t *testing.T) {
	rnd := make([]byte, 100_000)
	rand.New(rand.NewSource(2)).Read(rnd)
	inputs := map[string][]byte{
		"empty":           nil,
		"random":          rnd,
		"header only":     []byte("go 1.26 trace\x00\x00\x00"),
		"header 1.22":     []byte("go 1.22 trace\x00\x00\x00"),
		"old format":      []byte("go 1.21 trace\x00\x00\x00\x00\x00"),
		"future format":   []byte("go 1.99 trace\x00\x00\x00"),
		"header+garbage":  append([]byte("go 1.26 trace\x00\x00\x00"), rnd[:5000]...),
		"build failure":   []byte("# example.com/app\n./main.go:3:2: undefined: x\n"),
		"test failure":    []byte("--- FAIL: TestX (0.00s)\nFAIL\texample.com/app\t0.01s\nFAIL\n"),
		"panic":           []byte("panic: boom\n\ngoroutine 1 [running]:\nmain.main()\n"),
		"one newline":     []byte("\n"),
		"one zero byte":   {0},
		"header and zero": append([]byte("go 1.26 trace\x00\x00\x00"), make([]byte, 64)...),
	}
	for name, data := range inputs {
		for _, failOn := range []string{"warn", "never"} {
			out, errs, code := runFile(t, data, "--fail-on", failOn)
			if code != 3 {
				t.Errorf("%s (--fail-on %s): exit %d, want 3\nstdout: %s", name, failOn, code, out)
			}
			if out != "" {
				t.Errorf("%s (--fail-on %s): printed a result:\n%s", name, failOn, out)
			}
			if !strings.Contains(errs, "can't trust this input") {
				t.Errorf("%s: stderr = %q", name, errs)
			}
		}
	}
}

func TestMissingPathAndFolder(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{filepath.Join(t.TempDir(), "nope.out")}, &out, &errb); code != 3 || out.Len() != 0 {
		t.Errorf("missing file: exit %d, stdout %q", code, out.String())
	}
	out.Reset()
	if code := run([]string{t.TempDir()}, &out, &errb); code != 3 || out.Len() != 0 {
		t.Errorf("folder: exit %d, stdout %q", code, out.String())
	}
}

func TestBadOptionsExit2(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"a.out", "b.out"},
		{"--top", "0", "a.out"},
		{"--top-tasks", "0", "a.out"},
		{"--top-tasks", "-1", "a.out"},
		{"--format", "xml", "a.out"},
		{"--fail-on", "error", "a.out"},
		{"--expect-duration", "-1s", "a.out"},
		{"--expect-duration", "soon", "a.out"},
		{"--nope", "a.out"},
	} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
		if out.Len() != 0 {
			t.Errorf("%v: printed %q", args, out.String())
		}
	}
	var out, errb bytes.Buffer
	if code := run([]string{"--version"}, &out, &errb); code != 0 || out.String() != "waitedon "+version+"\n" {
		t.Errorf("--version: exit %d, %q", code, out.String())
	}
}

func TestTopTasks(t *testing.T) {
	path := filepath.Join("..", "..", "examples", "lockwait", "trace.out")
	render := func(args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		args = append(args, "--fail-on", "never", path)
		if code := run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("%v: exit %d, stderr: %s", args, code, &stderr)
		}
		return stdout.String()
	}
	if defaultText := render(); defaultText != render("--top-tasks", "1") || strings.Contains(defaultText, "rank 2 (task ") {
		t.Fatal("default text must show the same breakdown as --top-tasks 1")
	}
	text := render("--top-tasks", "2")
	if !strings.Contains(text, "slowest (task ") || !strings.Contains(text, "rank 2 (task ") || strings.Contains(text, "rank 3 (task ") {
		t.Fatal("text must show exactly the first two task breakdowns")
	}
	defaultJSON := render("--format", "json")
	if defaultJSON != render("--format", "json", "--top-tasks", "1") || strings.Contains(defaultJSON, `"topTasks"`) {
		t.Fatal("default JSON must keep the original single-task format")
	}
	var report Report
	if err := json.Unmarshal([]byte(render("--format", "json", "--top-tasks", "2")), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Tasks) != 1 || report.Tasks[0].Name != "request" {
		t.Fatalf("tasks = %+v, want one request group", report.Tasks)
	}
	task := report.Tasks[0]
	if len(task.TopTasks) != 2 || task.Slowest == nil {
		t.Fatalf("request group has %d ranked tasks and slowest %v", len(task.TopTasks), task.Slowest)
	}
	first, second := task.TopTasks[0], task.TopTasks[1]
	if first.ID != task.Slowest.ID || first.Duration < second.Duration || (first.Duration == second.Duration && first.ID >= second.ID) {
		t.Fatalf("ranked tasks are not in expected order: %+v, %+v (slowest %+v)", first, second, task.Slowest)
	}
}
