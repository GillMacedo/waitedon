// Command allocs runs requests that each build a large temporary slice of
// small objects, with GOGC at 25, and writes a Go execution trace of the run.
//
// The heap is small and refills fast, so the GC runs often and makes the
// allocating goroutines help with marking (mark assists).
//
//	go run -trimpath ./examples/allocs -d 100ms -o examples/allocs/trace.out
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"runtime/debug"
	"runtime/trace"
	"sync"
	"time"
)

type node struct {
	next *node
	val  [6]int64
}

var keep []*node

func work(n int) int64 {
	var head *node
	for i := 0; i < n; i++ {
		head = &node{next: head}
		head.val[0] = int64(i)
	}
	var s int64
	for p := head; p != nil; p = p.next {
		s += p.val[0]
	}
	return s
}

func main() {
	out := flag.String("o", "trace.out", "trace file to write")
	dur := flag.Duration("d", 300*time.Millisecond, "how long to run")
	flag.Parse()
	debug.SetGCPercent(25)

	// A live heap of linked nodes for the GC to scan on every cycle.
	for i := 0; i < 200_000; i++ {
		keep = append(keep, &node{})
	}

	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	if err := trace.Start(f); err != nil {
		log.Fatal(err)
	}

	stop := time.Now().Add(*dur)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(stop) {
				_, task := trace.NewTask(context.Background(), "request")
				work(20_000)
				task.End()
			}
		}()
	}
	wg.Wait()

	trace.Stop()
	if err := f.Close(); err != nil {
		log.Fatal(err)
	}
}
