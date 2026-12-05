// Command starved runs short requests next to CPU-bound batch goroutines on
// two Ps, and writes a Go execution trace of the run.
//
// Each request needs about 50µs of CPU and one 200µs call to a backend.
// When the backend answers, the request is ready to run again, but it waits
// behind the batch goroutines for a P, so most of its time is spent ready to
// run.
//
//	go run -trimpath ./examples/starved -o examples/starved/trace.out
package main

import (
	"context"
	"flag"
	"hash/crc32"
	"log"
	"os"
	"runtime"
	"runtime/trace"
	"sync"
	"sync/atomic"
	"time"
)

var sink atomic.Uint32

func burn(d time.Duration) {
	buf := make([]byte, 4096)
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		sink.Add(crc32.ChecksumIEEE(buf))
	}
}

func main() {
	out := flag.String("o", "trace.out", "trace file to write")
	batch := flag.Int("batch", 8, "CPU-bound batch goroutines")
	dur := flag.Duration("d", 300*time.Millisecond, "how long to run")
	flag.Parse()
	runtime.GOMAXPROCS(2)

	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	if err := trace.Start(f); err != nil {
		log.Fatal(err)
	}

	stop := time.Now().Add(*dur)
	var wg sync.WaitGroup
	for i := 0; i < *batch; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(stop) {
				burn(5 * time.Millisecond)
			}
		}()
	}
	// The backend answers each call after 200µs.
	calls := make(chan chan struct{})
	go func() {
		for reply := range calls {
			time.Sleep(200 * time.Microsecond)
			reply <- struct{}{}
		}
	}()
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reply := make(chan struct{})
			for time.Now().Before(stop) {
				_, task := trace.NewTask(context.Background(), "request")
				burn(25 * time.Microsecond)
				calls <- reply
				<-reply
				burn(25 * time.Microsecond)
				task.End()
				time.Sleep(2 * time.Millisecond)
			}
		}()
	}
	wg.Wait()
	close(calls)

	trace.Stop()
	if err := f.Close(); err != nil {
		log.Fatal(err)
	}
}
