package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/GillMacedo/waitedon/plugin/scripts/internal/trace"
)

// Report is the result, also printed by --format json.
type Report struct {
	Tool        string        `json:"tool"`
	Version     string        `json:"version"`
	File        string        `json:"file"`
	Format      string        `json:"traceFormat"`
	Duration    time.Duration `json:"durationNs"`
	GOMAXPROCS  uint64        `json:"gomaxprocs"`
	Generations int           `json:"generations"`
	Goroutines  int           `json:"goroutines"`
	Ran         int           `json:"goroutinesThatRan"`

	Running  time.Duration `json:"runningNs"`
	Runnable time.Duration `json:"runnableNs"`
	// RunnableBusy is the part of Runnable during which every P was
	// running a goroutine, so the wait was for a CPU and not for the
	// scheduler or the OS to wake a thread.
	RunnableBusy time.Duration            `json:"runnableAllPsBusyNs"`
	Waiting      map[string]time.Duration `json:"waitingNsByKind"`
	CPUUse       float64                  `json:"cpuUse"`

	Sched   SchedStats    `json:"scheduler"`
	GC      GCStats       `json:"gc"`
	Sites   []SiteStats   `json:"waitSites"`
	Stuck   []SiteStats   `json:"stillWaitingAtEnd"`
	Tasks   []TaskStats   `json:"tasks"`
	Regions []RegionStats `json:"regions"`

	Findings []Finding `json:"findings"`
}

type SchedStats struct {
	Waits int           `json:"waits"`
	Total time.Duration `json:"totalNs"`
	P99   time.Duration `json:"p99Ns"`
	Max   time.Duration `json:"maxNs"`
}

type GCStats struct {
	Cycles       int           `json:"cycles"`
	STWCount     int           `json:"stwPauses"`
	STWTotal     time.Duration `json:"stwTotalNs"`
	STWMax       time.Duration `json:"stwMaxNs"`
	STWMaxReason string        `json:"stwMaxReason"`
	Assist       time.Duration `json:"markAssistNs"`
}

type SiteStats struct {
	Kind        string        `json:"kind"`
	Frames      []frameInfo   `json:"frames"`
	Total       time.Duration `json:"totalNs"`
	Count       int           `json:"count"`
	Max         time.Duration `json:"maxNs"`
	Generations int           `json:"generations"`
	Goroutines  int           `json:"goroutines"`
	// FromStart counts waits that had begun before the trace started, so
	// their durations are lower bounds.
	FromStart int `json:"fromStart"`
}

type TaskStats struct {
	Name       string        `json:"name"`
	Count      int           `json:"count"`
	Incomplete int           `json:"incomplete"`
	P50        time.Duration `json:"p50Ns"`
	P90        time.Duration `json:"p90Ns"`
	Max        time.Duration `json:"maxNs"`
	Slowest    *TaskDetail   `json:"slowest,omitempty"`
}

type TaskDetail struct {
	ID       uint64        `json:"id"`
	Duration time.Duration `json:"durationNs"`
	Running  time.Duration `json:"runningNs"`
	Runnable time.Duration `json:"runnableNs"`
	// RunnableBusy is the part of Runnable during which every P was
	// running a goroutine, so the wait was for a CPU and not for the
	// scheduler or the OS to wake a thread.
	RunnableBusy time.Duration            `json:"runnableAllPsBusyNs"`
	Waiting      map[string]time.Duration `json:"waitingNsByKind"`
	TopSite      *SiteStats               `json:"topWaitSite,omitempty"`
}

type RegionStats struct {
	Name    string        `json:"name"`
	Count   int           `json:"count"`
	P50     time.Duration `json:"p50Ns"`
	P90     time.Duration `json:"p90Ns"`
	Max     time.Duration `json:"maxNs"`
	Slowest *RegionDetail `json:"slowest,omitempty"`
}

// RegionDetail is the longest run of one region name, and the goroutine it ran on.
type RegionDetail struct {
	Goroutine uint64        `json:"goroutine"`
	Duration  time.Duration `json:"durationNs"`
}

type Finding struct {
	Code    string   `json:"code"`
	Level   string   `json:"level"`
	Message string   `json:"message"`
	Details []string `json:"details"`
	Fix     string   `json:"fix"`
}

type siteAgg struct {
	kind  int32
	site  int32
	total time.Duration
	count int
	max   time.Duration
	gs    map[trace.GoID]bool
	from  int
}

// build turns the analyzed events into a report. It returns an untrusted
// error when the trace has nothing to analyze.
func (a *analyzer) build(file string, cfg config) (*Report, error) {
	a.finish()
	rep := &Report{
		Tool:       "waitedon",
		Version:    version,
		File:       file,
		Format:     a.version,
		Duration:   a.last.Sub(a.first),
		GOMAXPROCS: a.gomaxprocs,
		Waiting:    map[string]time.Duration{},
	}
	if rep.GOMAXPROCS == 0 {
		rep.GOMAXPROCS = uint64(len(a.procs))
	}
	if a.syncs > 1 {
		rep.Generations = a.syncs - 1
	}

	ended := map[[2]int32]*siteAgg{}
	open := map[[2]int32]*siteAgg{}
	var schedWaits []time.Duration
	var allRunning time.Duration
	userRan := 0
	for _, g := range a.gs {
		for _, s := range g.segs {
			if s.st == stRunning {
				allRunning += s.end.Sub(s.start)
			}
		}
		if !userGoroutine(g) {
			continue
		}
		rep.Goroutines++
		if g.ran {
			userRan++
		}
		for _, s := range g.segs {
			d := s.end.Sub(s.start)
			switch s.st {
			case stRunning:
				rep.Running += d
			case stRunnable:
				rep.Runnable += d
				if !s.open && !s.fromStart {
					schedWaits = append(schedWaits, d)
				}
			case stWaiting, stSyscall:
				rep.Waiting[a.kinds[s.kind]] += d
				m := ended
				if s.open {
					m = open
				}
				k := [2]int32{s.kind, s.site}
				agg := m[k]
				if agg == nil {
					agg = &siteAgg{kind: s.kind, site: s.site, gs: map[trace.GoID]bool{}}
					m[k] = agg
				}
				agg.total += d
				agg.count++
				if d > agg.max {
					agg.max = d
				}
				agg.gs[g.id] = true
				if s.fromStart {
					agg.from++
				}
			}
		}
	}
	rep.Ran = userRan
	busy := a.busyIntervals(int(rep.GOMAXPROCS))
	for _, g := range a.gs {
		if !userGoroutine(g) {
			continue
		}
		for _, s := range g.segs {
			if s.st == stRunnable {
				rep.RunnableBusy += busy.overlap(s.start, s.end)
			}
		}
	}
	if a.events == 0 || rep.Duration <= 0 {
		return nil, refuse("%s: the trace has no events, so there is nothing to analyze", file)
	}
	if cfg.expect > 0 && float64(rep.Duration) < 0.9*float64(cfg.expect) {
		return nil, refuse("%s: the trace covers %s, but --expect-duration is %s. The file was probably cut off; capture or copy it again", file, dur(rep.Duration), dur(cfg.expect))
	}
	if userRan == 0 {
		return nil, refuse("%s: no goroutine of the program ran during the trace (only the runtime's own), so there is nothing to analyze. Trace while the program does the work you want to look at", file)
	}
	if rep.GOMAXPROCS > 0 {
		rep.CPUUse = float64(allRunning) / (float64(rep.Duration) * float64(rep.GOMAXPROCS))
	}

	rep.Sched = SchedStats{Waits: len(schedWaits), Total: sumDur(schedWaits), P99: percentile(schedWaits, 0.99), Max: maxDur(schedWaits)}

	rep.GC.Cycles = a.gcCycles
	for _, p := range a.stw {
		rep.GC.STWCount++
		rep.GC.STWTotal += p.dur
		if p.dur > rep.GC.STWMax {
			rep.GC.STWMax = p.dur
			rep.GC.STWMaxReason = p.reason
		}
	}
	// A goroutine stays inside its mark assist range while it waits for
	// marking work, so count only the time it was running.
	for id, ranges := range a.assist {
		g := a.gs[id]
		if g == nil || !userGoroutine(g) {
			continue
		}
		for _, r := range ranges {
			for _, s := range g.segs {
				if s.st != stRunning {
					continue
				}
				lo, hi := s.start, s.end
				if lo < r[0] {
					lo = r[0]
				}
				if hi > r[1] {
					hi = r[1]
				}
				if hi > lo {
					rep.GC.Assist += hi.Sub(lo)
				}
			}
		}
	}

	rep.Sites = a.siteList(ended)
	rep.Stuck = a.siteList(open)
	sum := a.summarizer.Finalize()
	rep.Tasks = a.tasks(cfg, sum)
	rep.Regions = a.regions(sum)
	rep.Findings = a.findings(rep, cfg)
	// Print empty lists as [] in JSON, not null.
	if rep.Sites == nil {
		rep.Sites = []SiteStats{}
	}
	if rep.Stuck == nil {
		rep.Stuck = []SiteStats{}
	}
	if rep.Tasks == nil {
		rep.Tasks = []TaskStats{}
	}
	if rep.Regions == nil {
		rep.Regions = []RegionStats{}
	}
	if rep.Findings == nil {
		rep.Findings = []Finding{}
	}
	return rep, nil
}

func (a *analyzer) siteList(m map[[2]int32]*siteAgg) []SiteStats {
	var out []SiteStats
	for _, agg := range m {
		s := SiteStats{
			Kind:       a.kinds[agg.kind],
			Total:      agg.total,
			Count:      agg.count,
			Max:        agg.max,
			Goroutines: len(agg.gs),
			FromStart:  agg.from,
		}
		if agg.site >= 0 {
			s.Frames = a.sites[agg.site].frames
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return siteName(out[i].Frames) < siteName(out[j].Frames)
	})
	return out
}

// regions summarizes the trace.WithRegion regions by name. Every region belongs to the goroutine
// that ran it, so the goroutines' lists are the place to count them once.
func (a *analyzer) regions(sum *trace.Summary) []RegionStats {
	durations := map[string][]time.Duration{}
	slowest := map[string]RegionDetail{}
	for _, g := range sum.Goroutines {
		for _, r := range g.Regions {
			if r.Start == nil || r.End == nil || r.Name == "" {
				continue
			}
			d := r.End.Time().Sub(r.Start.Time())
			durations[r.Name] = append(durations[r.Name], d)
			if prev, ok := slowest[r.Name]; !ok || d > prev.Duration || (d == prev.Duration && uint64(g.ID) < prev.Goroutine) {
				slowest[r.Name] = RegionDetail{Goroutine: uint64(g.ID), Duration: d}
			}
		}
	}
	var out []RegionStats
	for name, ds := range durations {
		st := RegionStats{
			Name:  name,
			Count: len(ds),
			P50:   percentile(ds, 0.50),
			P90:   percentile(ds, 0.90),
			Max:   maxDur(ds),
		}
		if d, ok := slowest[name]; ok {
			st.Slowest = &d
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Max != out[j].Max {
			return out[i].Max > out[j].Max
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// tasks summarizes the runtime/trace tasks by name, and breaks down the
// slowest task of each name.
func (a *analyzer) tasks(cfg config, sum *trace.Summary) []TaskStats {
	byName := map[string][]*trace.UserTaskSummary{}
	incomplete := map[string]int{}
	for _, t := range sum.Tasks {
		if t.Name == "" {
			continue
		}
		if !t.Complete() {
			incomplete[t.Name]++
			continue
		}
		byName[t.Name] = append(byName[t.Name], t)
	}
	for n := range incomplete {
		if _, ok := byName[n]; !ok {
			byName[n] = nil
		}
	}
	var out []TaskStats
	for name, ts := range byName {
		st := TaskStats{Name: name, Count: len(ts), Incomplete: incomplete[name]}
		var ds []time.Duration
		var slowest *trace.UserTaskSummary
		var slowestD time.Duration
		for _, t := range ts {
			d := t.End.Time().Sub(t.Start.Time())
			ds = append(ds, d)
			if slowest == nil || d > slowestD || (d == slowestD && t.ID < slowest.ID) {
				slowest, slowestD = t, d
			}
		}
		st.P50 = percentile(ds, 0.50)
		st.P90 = percentile(ds, 0.90)
		st.Max = maxDur(ds)
		if slowest != nil {
			st.Slowest = a.taskDetail(slowest)
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Max != out[j].Max {
			return out[i].Max > out[j].Max
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// taskDetail clips the timelines of the task's goroutines to the task's
// start and end, and adds up what they did.
func (a *analyzer) taskDetail(t *trace.UserTaskSummary) *TaskDetail {
	start, end := t.Start.Time(), t.End.Time()
	d := &TaskDetail{ID: uint64(t.ID), Duration: end.Sub(start), Waiting: map[string]time.Duration{}}
	sites := map[[2]int32]*siteAgg{}
	ids := make([]trace.GoID, 0, len(t.Goroutines))
	for id := range t.Goroutines {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		g := a.gs[id]
		if g == nil {
			continue
		}
		for _, s := range g.segs {
			lo, hi := s.start, s.end
			if lo < start {
				lo = start
			}
			if hi > end {
				hi = end
			}
			if hi <= lo {
				continue
			}
			dur := hi.Sub(lo)
			switch s.st {
			case stRunning:
				d.Running += dur
			case stRunnable:
				d.Runnable += dur
			default:
				d.Waiting[a.kinds[s.kind]] += dur
				k := [2]int32{s.kind, s.site}
				agg := sites[k]
				if agg == nil {
					agg = &siteAgg{kind: s.kind, site: s.site, gs: map[trace.GoID]bool{}}
					sites[k] = agg
				}
				agg.total += dur
				agg.count++
				if dur > agg.max {
					agg.max = dur
				}
				agg.gs[id] = true
			}
		}
	}
	if list := a.siteList(sites); len(list) > 0 {
		top := list[0]
		d.TopSite = &top
	}
	return d
}

func sumDur(ds []time.Duration) time.Duration {
	var s time.Duration
	for _, d := range ds {
		s += d
	}
	return s
}

func maxDur(ds []time.Duration) time.Duration {
	var m time.Duration
	for _, d := range ds {
		if d > m {
			m = d
		}
	}
	return m
}

// percentile returns the nearest-rank percentile of ds.
func percentile(ds []time.Duration, p float64) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	rank := int(math.Ceil(p*float64(len(s)))) - 1
	if rank < 0 {
		rank = 0
	}
	return s[rank]
}

// dur prints a duration with three significant digits.
func dur(d time.Duration) string {
	switch {
	case d <= 0:
		return "0"
	case d >= time.Second:
		return trimFloat(d.Seconds()) + "s"
	case d >= time.Millisecond:
		return trimFloat(float64(d)/float64(time.Millisecond)) + "ms"
	case d >= time.Microsecond:
		return trimFloat(float64(d)/float64(time.Microsecond)) + "µs"
	}
	return fmt.Sprintf("%dns", int64(d))
}

func trimFloat(v float64) string {
	var s string
	switch {
	case v >= 100:
		s = fmt.Sprintf("%.0f", v)
	case v >= 10:
		s = fmt.Sprintf("%.1f", v)
	default:
		s = fmt.Sprintf("%.2f", v)
	}
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

func pct(part, whole time.Duration) string {
	if whole <= 0 {
		return "0%"
	}
	v := 100 * float64(part) / float64(whole)
	if v > 0 && v < 1 {
		return "<1%"
	}
	return fmt.Sprintf("%.0f%%", v)
}

func siteName(fs []frameInfo) string {
	if len(fs) == 0 {
		return "(no stack)"
	}
	return fs[0].Func
}

func frameLine(f frameInfo) string {
	return fmt.Sprintf("%s %s:%d", f.Func, f.File, f.Line)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// intervals is a sorted list of disjoint [start, end) intervals with the
// running total of their lengths, for overlap queries.
type intervals struct {
	start, end []trace.Time
	cum        []time.Duration // cum[i] is the length of intervals before i
}

// busyIntervals returns the times when at least procs goroutines were
// running, which means every P was busy.
func (a *analyzer) busyIntervals(procs int) intervals {
	var iv intervals
	if procs <= 0 {
		return iv
	}
	type edge struct {
		t     trace.Time
		delta int
	}
	var edges []edge
	for _, g := range a.gs {
		for _, s := range g.segs {
			if s.st == stRunning && s.end > s.start {
				edges = append(edges, edge{s.start, +1}, edge{s.end, -1})
			}
		}
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].t != edges[j].t {
			return edges[i].t < edges[j].t
		}
		return edges[i].delta < edges[j].delta
	})
	n := 0
	var since trace.Time
	var total time.Duration
	for _, e := range edges {
		was := n >= procs
		n += e.delta
		now := n >= procs
		switch {
		case !was && now:
			since = e.t
		case was && !now && e.t > since:
			iv.start = append(iv.start, since)
			iv.end = append(iv.end, e.t)
			iv.cum = append(iv.cum, total)
			total += e.t.Sub(since)
		}
	}
	return iv
}

// overlap returns how much of [lo, hi) the intervals cover.
func (iv intervals) overlap(lo, hi trace.Time) time.Duration {
	if hi <= lo || len(iv.start) == 0 {
		return 0
	}
	// First interval that ends after lo.
	i := sort.Search(len(iv.end), func(k int) bool { return iv.end[k] > lo })
	var d time.Duration
	for ; i < len(iv.start) && iv.start[i] < hi; i++ {
		s, e := iv.start[i], iv.end[i]
		if s < lo {
			s = lo
		}
		if e > hi {
			e = hi
		}
		if e > s {
			d += e.Sub(s)
		}
	}
	return d
}
