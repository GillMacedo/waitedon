package main

import (
	"strings"
	"time"

	"github.com/GillMacedo/waitedon/plugin/scripts/internal/trace"
)

// state is what a goroutine was doing during a segment of its timeline.
type state uint8

const (
	stRunning state = iota
	stRunnable
	stWaiting
	stSyscall
)

// segment is one stretch of a goroutine's timeline in one state.
type segment struct {
	start, end trace.Time
	st         state
	kind       int32 // index into analyzer.kinds, for stWaiting and stSyscall
	site       int32 // index into analyzer.sites, or -1
	fromStart  bool  // the state was already in progress when the trace began
	open       bool  // the state was still in progress when the trace ended
}

type gstate struct {
	id      trace.GoID
	name    string // entry function, from the deepest frame of the longest stack seen
	depth   int
	cur     *segment
	segs    []segment
	ran     bool
	created bool // created during the trace
	ended   bool
}

// site is where goroutines waited: the first frame outside the runtime and
// the standard library's blocking primitives, plus up to two callers.
type site struct {
	frames []frameInfo
}

type frameInfo struct {
	Func string `json:"func"`
	File string `json:"file"`
	Line uint64 `json:"line"`
}

// wakerTally counts, for one wait site, which stack most often made its
// goroutines runnable again. For a lock that stack is the code that released
// the lock.
type wakerTally struct {
	counts map[string]int
	frames map[string][]frameInfo
	total  int
}

type rangeKey struct {
	scope trace.ResourceID
	name  string
}

type stwPause struct {
	reason string
	dur    time.Duration
	at     trace.Time
}

type analyzer struct {
	first, last trace.Time
	events      int
	syncs       int // the reader emits one Sync per generation, plus one at the end

	gs     map[trace.GoID]*gstate
	kinds  []string
	kindID map[string]int32
	sites  []site
	siteID map[string]int32
	wakers map[int32]*wakerTally

	gomaxprocs uint64
	procs      map[trace.ProcID]bool

	openRanges map[rangeKey]trace.Time
	stw        []stwPause
	gcCycles   int
	assist     map[trace.GoID][][2]trace.Time // GC mark assist ranges per goroutine

	summarizer *trace.Summarizer
	version    string
}

func newAnalyzer() *analyzer {
	return &analyzer{
		gs:         map[trace.GoID]*gstate{},
		kindID:     map[string]int32{},
		siteID:     map[string]int32{},
		wakers:     map[int32]*wakerTally{},
		procs:      map[trace.ProcID]bool{},
		openRanges: map[rangeKey]trace.Time{},
		assist:     map[trace.GoID][][2]trace.Time{},
		summarizer: trace.NewSummarizer(),
	}
}

func (a *analyzer) kind(name string) int32 {
	if id, ok := a.kindID[name]; ok {
		return id
	}
	id := int32(len(a.kinds))
	a.kinds = append(a.kinds, name)
	a.kindID[name] = id
	return id
}

func (a *analyzer) g(id trace.GoID) *gstate {
	g := a.gs[id]
	if g == nil {
		g = &gstate{id: id}
		a.gs[id] = g
	}
	return g
}

func (a *analyzer) event(ev *trace.Event) {
	t := ev.Time()
	if a.events == 0 {
		a.first = t
	}
	a.events++
	if t > a.last {
		a.last = t
	}
	// The summarizer keeps pointers to task and region events, so give it
	// its own copy.
	cp := *ev
	a.summarizer.Event(&cp)

	if p := ev.Proc(); p != trace.NoProc {
		a.procs[p] = true
	}

	switch ev.Kind() {
	case trace.EventSync:
		a.syncs++
	case trace.EventMetric:
		m := ev.Metric()
		if m.Name == "/sched/gomaxprocs:threads" && m.Value.Kind() == trace.ValueUint64 {
			a.gomaxprocs = m.Value.Uint64()
		}
	case trace.EventRangeBegin, trace.EventRangeActive:
		r := ev.Range()
		k := rangeKey{r.Scope, r.Name}
		if _, ok := a.openRanges[k]; !ok {
			a.openRanges[k] = t
		}
		if ev.Kind() == trace.EventRangeBegin && r.Name == "GC concurrent mark phase" {
			a.gcCycles++
		}
	case trace.EventRangeEnd:
		r := ev.Range()
		k := rangeKey{r.Scope, r.Name}
		start, ok := a.openRanges[k]
		if !ok {
			break
		}
		delete(a.openRanges, k)
		d := t.Sub(start)
		switch {
		case strings.HasPrefix(r.Name, "stop-the-world ("):
			a.stw = append(a.stw, stwPause{reason: strings.TrimSuffix(strings.TrimPrefix(r.Name, "stop-the-world ("), ")"), dur: d, at: start})
		case r.Name == "GC mark assist" && r.Scope.Kind == trace.ResourceGoroutine:
			a.assist[r.Scope.Goroutine()] = append(a.assist[r.Scope.Goroutine()], [2]trace.Time{start, t})
		}
	case trace.EventStateTransition:
		st := ev.StateTransition()
		if st.Resource.Kind != trace.ResourceGoroutine {
			break
		}
		a.transition(ev, st)
	}
}

func (a *analyzer) transition(ev *trace.Event, st trace.StateTransition) {
	t := ev.Time()
	from, to := st.Goroutine()
	g := a.g(st.Resource.Goroutine())

	// st.Stack is the stack of the goroutine that changes state. The
	// event's own stack belongs to the goroutine that caused the change,
	// such as the one that unblocked it, so use it only when they are the
	// same goroutine.
	stack := st.Stack
	if stack == trace.NoStack && ev.Goroutine() == st.Resource.Goroutine() {
		stack = ev.Stack()
	}
	var frames []trace.StackFrame
	if stack != trace.NoStack {
		frames = stack.Frames()
		if len(frames) > g.depth {
			g.depth = len(frames)
			g.name = frames[len(frames)-1].Func
		}
	}
	if from == to {
		return
	}
	if from == trace.GoWaiting && to == trace.GoRunnable && g.cur != nil && g.cur.st == stWaiting && g.cur.site >= 0 {
		// The event's own stack belongs to the goroutine that made this one
		// runnable, such as the one that released the lock.
		if stk := ev.Stack(); stk != trace.NoStack {
			a.woke(g.cur.site, stk.Frames())
		}
	}
	if from == trace.GoNotExist {
		g.created = true
	}

	// Close the current segment.
	fromStart := false
	if g.cur != nil {
		g.cur.end = t
		g.segs = append(g.segs, *g.cur)
		g.cur = nil
	} else if from == trace.GoUndetermined {
		fromStart = true
	}

	seg := &segment{start: t, site: -1, fromStart: fromStart}
	switch to {
	case trace.GoRunning:
		seg.st = stRunning
		g.ran = true
	case trace.GoRunnable:
		seg.st = stRunnable
	case trace.GoWaiting:
		seg.st = stWaiting
		kind := waitKind(st.Reason, frames)
		seg.kind = a.kind(kind)
		seg.site = a.site(frames)
	case trace.GoSyscall:
		seg.st = stSyscall
		seg.kind = a.kind("syscall")
		seg.site = a.site(frames)
	case trace.GoNotExist:
		g.ended = true
		return
	default:
		return
	}
	g.cur = seg
}

// woke records the stack that unblocked a goroutine, for the site it waited at.
func (a *analyzer) woke(site int32, frames []trace.StackFrame) {
	fr := unblockFrames(frames)
	if len(fr) == 0 {
		return
	}
	t := a.wakers[site]
	if t == nil {
		t = &wakerTally{counts: map[string]int{}, frames: map[string][]frameInfo{}}
		a.wakers[site] = t
	}
	key := frameLine(fr[0])
	if _, ok := t.frames[key]; !ok {
		t.frames[key] = fr
	}
	t.counts[key]++
	t.total++
}

// unblockFrames trims the runtime, sync and syscall frames off the top of the
// stack that unblocked a goroutine, so what is left is the code that released
// the lock or handed over the value. When every frame is one of those, the
// leaf is kept so the wake still has a name.
func unblockFrames(frames []trace.StackFrame) []frameInfo {
	i := 0
	for i < len(frames) && skipFrame(frames[i].Func) {
		i++
	}
	if i == len(frames) {
		i = 0
	}
	end := i + 3
	if end > len(frames) {
		end = len(frames)
	}
	out := make([]frameInfo, 0, end-i)
	for _, f := range frames[i:end] {
		out = append(out, frameInfo{Func: f.Func, File: f.File, Line: f.Line})
	}
	return out
}

// finish closes the segments still open when the trace ended.
func (a *analyzer) finish() {
	for _, g := range a.gs {
		if g.cur != nil {
			g.cur.end = a.last
			g.cur.open = true
			g.segs = append(g.segs, *g.cur)
			g.cur = nil
		}
	}
	for k, start := range a.openRanges {
		if strings.HasPrefix(k.name, "stop-the-world (") {
			a.stw = append(a.stw, stwPause{reason: strings.TrimSuffix(strings.TrimPrefix(k.name, "stop-the-world ("), ")"), dur: a.last.Sub(start), at: start})
		}
		if k.name == "GC mark assist" && k.scope.Kind == trace.ResourceGoroutine {
			a.assist[k.scope.Goroutine()] = append(a.assist[k.scope.Goroutine()], [2]trace.Time{start, a.last})
		}
	}
}

// waitKind names what a goroutine waited on, from the runtime's block
// reason and, for the sync package, the outermost sync frame on the stack.
func waitKind(reason string, frames []trace.StackFrame) string {
	switch reason {
	case "sync", "sync.(*Cond).Wait":
		if k := syncKind(frames); k != "" {
			return k
		}
		if reason == "sync.(*Cond).Wait" {
			return "Cond.Wait"
		}
		return "sync"
	case "":
		return "unspecified"
	}
	return reason
}

// syncKind names the call a goroutine blocked in with reason "sync". The
// tracer drops the runtime's park frames, so the leaf frame is the call:
// sync.(*Mutex).Lock, sync.(*WaitGroup).Wait, or a runtime function such as
// runtime.gcStart that waits on a runtime semaphore. Park frames and the
// sync.runtime_* bridge functions are skipped in case a Go version keeps
// them. A sync.(*Mutex).Lock called by sync.(*RWMutex).Lock is the writer
// lock, so it is named RWMutex.Lock.
func syncKind(frames []trace.StackFrame) string {
	i := 0
	for i < len(frames) && (parkFrame(frames[i].Func) || isSyncBridge(frames[i].Func)) {
		i++
	}
	if i == len(frames) {
		return ""
	}
	fn := frames[i].Func
	if !isSyncFrame(fn) {
		switch fn {
		case "runtime.gcStart":
			return "GC start (runtime.gcStart)"
		case "runtime.gcMarkDone":
			return "GC mark termination (runtime.gcMarkDone)"
		}
		return "runtime semaphore (" + fn + ")"
	}
	name := syncAPIName(fn)
	for _, f := range frames[i+1:] {
		switch {
		case strings.HasPrefix(f.Func, "internal/sync."), f.Func == "sync.(*Mutex).Lock", f.Func == "sync.(*RWMutex).Lock", f.Func == "sync.(*RWMutex).RLock":
			name = syncAPIName(f.Func)
			continue
		}
		break
	}
	return name
}

func isSyncBridge(fn string) bool {
	return strings.HasPrefix(fn, "sync.runtime_") || strings.HasPrefix(fn, "internal/sync.runtime_") || strings.HasPrefix(fn, "runtime.sync_runtime_")
}

func isSyncFrame(fn string) bool {
	return strings.HasPrefix(fn, "sync.") || strings.HasPrefix(fn, "internal/sync.")
}

// parkFrame reports whether fn is one of the runtime functions every
// blocked goroutine passes through.
func parkFrame(fn string) bool {
	switch fn {
	case "runtime.gopark", "runtime.goparkunlock", "runtime.semacquire", "runtime.semacquire1", "runtime.notifyListWait":
		return true
	}
	return false
}

// syncAPIName turns "sync.(*RWMutex).RLock" into "RWMutex.RLock", and
// methods called from the API, such as "sync.(*Mutex).lockSlow", into
// their exported method.
func syncAPIName(fn string) string {
	fn = strings.TrimPrefix(fn, "internal/")
	fn = strings.TrimPrefix(fn, "sync.")
	fn = strings.Replace(fn, "(*", "", 1)
	fn = strings.Replace(fn, ")", "", 1)
	switch fn {
	case "Mutex.lockSlow", "Mutex.lock":
		return "Mutex.Lock"
	case "Once.doSlow":
		return "Once.Do"
	}
	return fn
}

// isGCKind reports whether a wait kind is a wait for the garbage collector.
func isGCKind(k string) bool {
	return strings.HasPrefix(k, "GC ") || k == "wait until GC ends"
}

// isLockKind reports whether a wait kind is waiting for a lock that another
// goroutine holds.
func isLockKind(k string) bool {
	switch k {
	case "Mutex.Lock", "RWMutex.Lock", "RWMutex.RLock":
		return true
	}
	return false
}

// skipFrame reports whether a frame belongs to the runtime or a standard
// library package that only passes the wait through, so the site should
// name its caller instead.
func skipFrame(fn string) bool {
	for _, p := range []string{
		"runtime.", "internal/", "sync.", "sync/atomic.", "syscall.", "time.",
		"os.", "net.", "bufio.", "io.", "crypto/tls.", "golang.org/x/sys/",
	} {
		if strings.HasPrefix(fn, p) {
			return true
		}
	}
	return false
}

func (a *analyzer) site(frames []trace.StackFrame) int32 {
	if len(frames) == 0 {
		return -1
	}
	i := 0
	for i < len(frames) && skipFrame(frames[i].Func) {
		i++
	}
	if i == len(frames) {
		// All runtime frames: name the leaf.
		i = 0
	}
	end := i + 3
	if end > len(frames) {
		end = len(frames)
	}
	var fs []frameInfo
	var key strings.Builder
	for _, f := range frames[i:end] {
		fs = append(fs, frameInfo{Func: f.Func, File: f.File, Line: f.Line})
		key.WriteString(f.Func)
		key.WriteByte(' ')
		key.WriteString(f.File)
		key.WriteByte(':')
		key.WriteString(uitoa(f.Line))
		key.WriteByte('\n')
	}
	k := key.String()
	if id, ok := a.siteID[k]; ok {
		return id
	}
	id := int32(len(a.sites))
	a.sites = append(a.sites, site{frames: fs})
	a.siteID[k] = id
	return id
}

func uitoa(v uint64) string {
	if v == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return string(b[i:])
}

// userGoroutine reports whether g runs the program's own code, as opposed
// to the runtime's goroutines and the tracer's.
func userGoroutine(g *gstate) bool {
	if g.name == "" {
		return false
	}
	if trace.IsSystemGoroutine(g.name) {
		return false
	}
	if strings.HasPrefix(g.name, "runtime/trace.") {
		return false
	}
	return true
}
