package main

import (
	"fmt"
	"time"
)

// Thresholds. They are documented in the README; change both together.
const (
	// WO101: goroutines waited on one lock site for at least this share of
	// the trace's wall time, added up over waits.
	lockShare = 0.10
	// WO102: while every P was busy, goroutines that were ready to run
	// waited for at least this share of the time they ran, and the slowest
	// 1% of waits lasted at least schedP99.
	schedShare = 0.25
	schedP99   = time.Millisecond
	// WO103: one stop-the-world pause at least this long. Pauses caused by
	// starting and stopping the trace are left out.
	stwLimit = 10 * time.Millisecond
	// WO104: mark assists took at least this share of the program's
	// running time.
	assistShare = 0.10
	// WO105: goroutines waited on a lock for the whole trace, in a trace
	// at least this long.
	stuckMinTrace = 100 * time.Millisecond
)

func (a *analyzer) findings(rep *Report, cfg config) []Finding {
	var out []Finding

	for _, s := range rep.Sites {
		if !isLockKind(s.Kind) {
			continue
		}
		if float64(s.Total) < lockShare*float64(rep.Duration) {
			continue
		}
		f := Finding{
			Code:  "WO101",
			Level: "warn",
			Message: fmt.Sprintf("Lock contention: goroutines waited %s in %s at %s during the %s trace, so on average %s goroutines were waiting for it at any moment",
				dur(s.Total), s.Kind, siteName(s.Frames), dur(rep.Duration), avg(s.Total, rep.Duration)),
			Details: []string{fmt.Sprintf("%s by %s, longest %s", plural(s.Count, "wait", "waits"), plural(s.Goroutines, "goroutine", "goroutines"), dur(s.Max))},
			Fix:     "Hold the lock for less time: compute outside it and lock only to read or store, shard the data, or use sync.RWMutex if most callers only read.",
		}
		for _, fr := range s.Frames {
			f.Details = append(f.Details, frameLine(fr))
		}
		if s.WokenBy != nil && len(s.WokenBy.Frames) > 0 {
			f.Details = append(f.Details, fmt.Sprintf("Unblocked by %s (%d of %d wakes)", frameLine(s.WokenBy.Frames[0]), s.WokenBy.Count, s.WokenBy.Total))
		}
		out = append(out, f)
	}

	if rep.Running > 0 && float64(rep.RunnableBusy) >= schedShare*float64(rep.Running) && rep.Sched.P99 >= schedP99 {
		out = append(out, Finding{
			Code:  "WO102",
			Level: "warn",
			Message: fmt.Sprintf("CPU starvation: ready goroutines waited %s while all %d Ps were busy, %s of the %s they ran; the slowest 1%% of waits took %s or more",
				dur(rep.RunnableBusy), rep.GOMAXPROCS, pct(rep.RunnableBusy, rep.Running), dur(rep.Running), dur(rep.Sched.P99)),
			Details: []string{fmt.Sprintf("GOMAXPROCS %d, CPU use %.0f%% of %d Ps, longest wait %s", rep.GOMAXPROCS, 100*rep.CPUUse, rep.GOMAXPROCS, dur(rep.Sched.Max))},
			Fix:     "The program needs more CPU than it gets: raise GOMAXPROCS or the CPU limit, cut CPU work on the hot path, or run fewer CPU-bound goroutines at once.",
		})
	}

	var worst *stwPause
	for i := range a.stw {
		p := &a.stw[i]
		if p.reason == "start trace" || p.reason == "stop trace" {
			continue
		}
		if p.dur >= stwLimit && (worst == nil || p.dur > worst.dur) {
			worst = p
		}
	}
	if worst != nil {
		out = append(out, Finding{
			Code:    "WO103",
			Level:   "warn",
			Message: fmt.Sprintf("A stop-the-world pause (%s) lasted %s; every goroutine stopped for that long", worst.reason, dur(worst.dur)),
			Details: []string{fmt.Sprintf("%s in total, %s", plural(rep.GC.STWCount, "pause", "pauses"), dur(rep.GC.STWTotal))},
			Fix:     "Long pauses usually come from a goroutine that doesn't reach a preemption point, a very large heap scan at mark termination, or calls such as runtime.ReadMemStats or runtime.GC on a hot path.",
		})
	}

	if rep.Running > 0 && float64(rep.GC.Assist) >= assistShare*float64(rep.Running) {
		out = append(out, Finding{
			Code:    "WO104",
			Level:   "warn",
			Message: fmt.Sprintf("GC mark assists took %s, %s of the program's %s of running time", dur(rep.GC.Assist), pct(rep.GC.Assist, rep.Running), dur(rep.Running)),
			Details: []string{fmt.Sprintf("%s in the trace; the program's goroutines also waited %s for the GC to start, finish marking or give them marking work", plural(rep.GC.Cycles, "GC cycle", "GC cycles"), dur(gcWait(rep)))},
			Fix:     "Goroutines that allocate during a GC cycle are made to help with marking. Allocate less on the hot path, reuse buffers, or raise GOGC or GOMEMLIMIT if memory allows.",
		})
	}

	if rep.Duration >= stuckMinTrace {
		for _, s := range rep.Stuck {
			if !isLockKind(s.Kind) || s.FromStart == 0 {
				continue
			}
			out = append(out, Finding{
				Code:    "WO105",
				Level:   "warn",
				Message: fmt.Sprintf("%s waited in %s at %s for the whole trace", plural(s.FromStart, "goroutine", "goroutines"), s.Kind, siteName(s.Frames)),
				Details: append([]string{"They were waiting when the trace started and still waiting when it ended, which can mean a lock that is never released"}, framesText(s.Frames)...),
				Fix:     "Take a goroutine dump (SIGQUIT or /debug/pprof/goroutine?debug=2) to see which goroutine holds the lock.",
			})
		}
	}
	return out
}

func framesText(fs []frameInfo) []string {
	var out []string
	for _, f := range fs {
		out = append(out, frameLine(f))
	}
	return out
}

// avg returns total/span as a number, such as "5.9" goroutines.
func avg(total, span time.Duration) string {
	if span <= 0 {
		return "?"
	}
	v := float64(total) / float64(span)
	if v >= 10 {
		return fmt.Sprintf("%.0f", v)
	}
	if v >= 1 {
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.2f", v)
}

// gcWait adds up the time the program's goroutines waited for the GC.
func gcWait(rep *Report) time.Duration {
	var d time.Duration
	for k, v := range rep.Waiting {
		if isGCKind(k) {
			d += v
		}
	}
	return d
}
