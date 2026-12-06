// Command waitedon reads a Go execution trace and prints, as text, where
// the program's goroutines spent their time: which locks, channels,
// network calls and syscalls they waited on and from where, how long ready
// goroutines waited for a CPU, stop-the-world pauses and GC assists, and
// the slowest runtime/trace tasks.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"
)

const version = "0.1.0"

// mayBeCutAt is the shortest trace that can be a file cut between two
// generations. The runtime starts a new generation about every second
// (defaultTraceAdvancePeriod in runtime/trace.go), so a shorter trace with
// one generation is complete. GODEBUG=traceadvanceperiod can shorten the
// period, which is why a trace with several generations gets the note too.
const mayBeCutAt = 950 * time.Millisecond

type config struct {
	top      int
	topTasks int
	format   string
	failOn   string
	expect   time.Duration
}

const usage = `usage: waitedon [--top N] [--top-tasks N] [--format text|json]
                [--fail-on warn|never] [--expect-duration D] TRACE

TRACE is a file written by runtime/trace, go test -trace,
/debug/pprof/trace or a trace.FlightRecorder, from Go 1.22 or newer.
--expect-duration refuses a trace shorter than 90% of D, such as a
5s capture from /debug/pprof/trace?seconds=5 that was cut off.

Exit codes: 0 no findings, 1 findings, 2 bad options,
3 the trace can't be trusted or has nothing to analyze (no result).
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("waitedon", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var cfg config
	fs.IntVar(&cfg.top, "top", 5, "")
	fs.IntVar(&cfg.topTasks, "top-tasks", 1, "")
	fs.StringVar(&cfg.format, "format", "text", "")
	fs.StringVar(&cfg.failOn, "fail-on", "warn", "")
	fs.DurationVar(&cfg.expect, "expect-duration", 0, "")
	showVersion := fs.Bool("version", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usage)
			return 0
		}
		fmt.Fprintf(stderr, "waitedon: %v\n%s", err, usage)
		return 2
	}
	if *showVersion {
		fmt.Fprintf(stdout, "waitedon %s\n", version)
		return 0
	}
	if fs.NArg() != 1 {
		fmt.Fprintf(stderr, "waitedon: pass exactly one trace file\n%s", usage)
		return 2
	}
	if cfg.top < 1 {
		fmt.Fprintf(stderr, "waitedon: --top must be 1 or more\n")
		return 2
	}
	if cfg.topTasks < 1 {
		fmt.Fprintf(stderr, "waitedon: --top-tasks must be 1 or more\n")
		return 2
	}
	if cfg.format != "text" && cfg.format != "json" {
		fmt.Fprintf(stderr, "waitedon: --format must be text or json\n")
		return 2
	}
	if cfg.expect < 0 {
		fmt.Fprintf(stderr, "waitedon: --expect-duration can't be negative\n")
		return 2
	}
	if cfg.failOn != "warn" && cfg.failOn != "never" {
		fmt.Fprintf(stderr, "waitedon: --fail-on must be warn or never\n")
		return 2
	}
	path := fs.Arg(0)

	rep, err := analyze(path, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "waitedon: can't trust this input, so there is no result.\n%v\n", err)
		return 3
	}

	var buf bytes.Buffer
	if cfg.format == "json" {
		enc := json.NewEncoder(&buf)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintf(stderr, "waitedon: %v\n", err)
			return 3
		}
	} else {
		writeText(&buf, rep, cfg)
	}
	stdout.Write(buf.Bytes())
	if len(rep.Findings) > 0 && cfg.failOn == "warn" {
		return 1
	}
	return 0
}

func analyze(path string, cfg config) (*Report, error) {
	data, err := readTrace(path)
	if err != nil {
		return nil, err
	}
	a := newAnalyzer()
	a.version = formatName(data)
	if err := parseTrace(path, data, a); err != nil {
		return nil, err
	}
	return a.build(path, cfg)
}

// formatName returns "go 1.26" for a trace whose header is "go 1.26 trace".
func formatName(data []byte) string {
	end := bytes.IndexByte(data, 0)
	if end < 0 || end > 32 {
		return "unknown"
	}
	return strings.TrimSuffix(string(data[:end]), " trace")
}

func writeText(w io.Writer, rep *Report, cfg config) {
	fmt.Fprintf(w, "waitedon: %s, %s trace format, %s, GOMAXPROCS %d, %s (%d ran)\n",
		rep.File, rep.Format, dur(rep.Duration), rep.GOMAXPROCS, plural(rep.Goroutines, "goroutine", "goroutines"), rep.Ran)

	fmt.Fprintf(w, "\nTime of the program's goroutines, added up\n")
	fmt.Fprintf(w, "  running %s, ready to run but not running %s (%s of it while all Ps were busy)\n",
		dur(rep.Running), dur(rep.Runnable), dur(rep.RunnableBusy))
	fmt.Fprintf(w, "  CPU use: %.0f%% of %d Ps, counting the runtime's goroutines\n", 100*rep.CPUUse, rep.GOMAXPROCS)
	if len(rep.Waiting) > 0 {
		fmt.Fprintf(w, "  waiting: %s\n", kindList(rep.Waiting))
	}
	fmt.Fprintf(w, "  scheduler: %s for a CPU, slowest 1%% %s or more, longest %s\n",
		plural(rep.Sched.Waits, "wait", "waits"), dur(rep.Sched.P99), dur(rep.Sched.Max))
	gc := fmt.Sprintf("  GC: %s, %s (%s in total", plural(rep.GC.Cycles, "cycle", "cycles"), plural(rep.GC.STWCount, "stop-the-world pause", "stop-the-world pauses"), dur(rep.GC.STWTotal))
	if rep.GC.STWCount > 0 {
		gc += fmt.Sprintf(", longest %s for %s", dur(rep.GC.STWMax), rep.GC.STWMaxReason)
	}
	gc += fmt.Sprintf("), mark assists %s\n", dur(rep.GC.Assist))
	fmt.Fprint(w, gc)

	fmt.Fprintf(w, "\nWaits that ended during the trace, by where they happened\n")
	if len(rep.Sites) == 0 {
		fmt.Fprintf(w, "  none\n")
	}
	for i, s := range rep.Sites {
		if i == cfg.top {
			fmt.Fprintf(w, "  ... %d more (--top)\n", len(rep.Sites)-cfg.top)
			break
		}
		writeSite(w, s)
	}

	if len(rep.Stuck) > 0 {
		fmt.Fprintf(w, "\nStill waiting when the trace ended\n")
		for i, s := range rep.Stuck {
			if i == cfg.top {
				fmt.Fprintf(w, "  ... %d more (--top)\n", len(rep.Stuck)-cfg.top)
				break
			}
			fmt.Fprintf(w, "  %s  %s, %s", padDur(s.Total), s.Kind, plural(s.Goroutines, "goroutine", "goroutines"))
			if s.FromStart > 0 {
				fmt.Fprintf(w, ", %d waiting for the whole trace", s.FromStart)
			}
			fmt.Fprintln(w)
			for _, f := range s.Frames {
				fmt.Fprintf(w, "         %s\n", frameLine(f))
			}
		}
	}

	if len(rep.Tasks) > 0 {
		fmt.Fprintf(w, "\nTasks (runtime/trace.NewTask)\n")
		for _, t := range rep.Tasks {
			fmt.Fprintf(w, "  %s: %d complete", t.Name, t.Count)
			if t.Incomplete > 0 {
				fmt.Fprintf(w, ", %d cut off by the trace's start or end", t.Incomplete)
			}
			if t.Count > 0 {
				fmt.Fprintf(w, ", median %s, p90 %s, slowest %s", dur(t.P50), dur(t.P90), dur(t.Max))
			}
			fmt.Fprintln(w)
			details := t.TopTasks
			if len(details) == 0 && t.Slowest != nil {
				details = []*TaskDetail{t.Slowest}
			}
			for i, d := range details {
				label := "slowest"
				if i > 0 {
					label = fmt.Sprintf("rank %d", i+1)
				}
				fmt.Fprintf(w, "    %s (task %d): running %s, waiting for a CPU %s", label, d.ID, dur(d.Running), dur(d.Runnable))
				if len(d.Waiting) > 0 {
					fmt.Fprintf(w, ", %s", kindList(d.Waiting))
				}
				fmt.Fprintln(w)
				if d.TopSite != nil {
					fmt.Fprintf(w, "    longest wait: %s %s at\n", dur(d.TopSite.Total), d.TopSite.Kind)
					for _, f := range d.TopSite.Frames {
						fmt.Fprintf(w, "      %s\n", frameLine(f))
					}
				}
			}
		}
	}

	if len(rep.Findings) > 0 {
		fmt.Fprintln(w)
		for _, f := range rep.Findings {
			fmt.Fprintf(w, "%s %s %s\n", strings.ToUpper(f.Level), f.Code, f.Message)
			for _, d := range f.Details {
				fmt.Fprintf(w, "  %s\n", d)
			}
			fmt.Fprintf(w, "  Fix: %s\n", f.Fix)
		}
		fmt.Fprintf(w, "\nResult: %s.\n", plural(len(rep.Findings), "finding", "findings"))
	} else {
		fmt.Fprintf(w, "\nResult: no findings. No lock wait, CPU wait, stop-the-world pause or GC assist crossed the thresholds in the README.\n")
	}
	fmt.Fprintf(w, "waitedon covers only the %s in this trace. Waits for idle work, such as a worker reading an empty channel or a server waiting for requests, are listed but are not problems.\n", dur(rep.Duration))
	if (rep.Duration >= mayBeCutAt || rep.Generations > 1) && cfg.expect == 0 {
		fmt.Fprintf(w, "The runtime writes a trace in generations, by default one per second. A file cut exactly between two of them, such as by a program that crashed before trace.Stop, still reads as complete: check that %s is as long as you traced, or pass --expect-duration.\n", dur(rep.Duration))
	}
}

func writeSite(w io.Writer, s SiteStats) {
	fmt.Fprintf(w, "  %s  %s, %s by %s, longest %s", padDur(s.Total), s.Kind, plural(s.Count, "wait", "waits"), plural(s.Goroutines, "goroutine", "goroutines"), dur(s.Max))
	if s.FromStart > 0 {
		fmt.Fprintf(w, " (%d began before the trace)", s.FromStart)
	}
	fmt.Fprintln(w)
	for _, f := range s.Frames {
		fmt.Fprintf(w, "         %s\n", frameLine(f))
	}
}

func padDur(d time.Duration) string {
	return fmt.Sprintf("%7s", dur(d))
}

// kindList prints wait kinds, longest first.
func kindList(m map[string]time.Duration) string {
	type kv struct {
		k string
		d time.Duration
	}
	var l []kv
	for k, d := range m {
		if d > 0 {
			l = append(l, kv{k, d})
		}
	}
	sort.Slice(l, func(i, j int) bool {
		if l[i].d != l[j].d {
			return l[i].d > l[j].d
		}
		return l[i].k < l[j].k
	})
	var parts []string
	for _, e := range l {
		parts = append(parts, e.k+" "+dur(e.d))
	}
	return strings.Join(parts, ", ")
}
