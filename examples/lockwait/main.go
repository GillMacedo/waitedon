// Command lockwait runs simulated requests that all go through one
// mutex-protected cache, and writes a Go execution trace of the run.
//
// Each request is a runtime/trace task. Under the lock, a request does
// about 200µs of work, so with 12 concurrent clients most of each request's
// time is spent waiting for the lock. With -fixed, it computes outside the
// lock and holds it only to read and store.
//
//	go run -trimpath ./examples/lockwait -o examples/lockwait/trace.out
//	go run -trimpath ./examples/lockwait -fixed -o examples/lockwait/fixed.out
package main

import (
	"context"
	"flag"
	"fmt"
	"hash/fnv"
	"log"
	"os"
	"runtime/trace"
	"sync"
	"time"
)

type cache struct {
	mu   sync.Mutex
	data map[string]uint64
}

// get holds the lock while it computes the value, which is the bug.
func (c *cache) get(key string) uint64 {
	if *fixed {
		return c.getFixed(key)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.data[key]; ok {
		return v
	}
	v := expensive(key)
	c.data[key] = v
	return v
}

// getFixed computes outside the lock and locks only to read and store.
func (c *cache) getFixed(key string) uint64 {
	c.mu.Lock()
	v, ok := c.data[key]
	c.mu.Unlock()
	if ok {
		return v
	}
	v = expensive(key)
	c.mu.Lock()
	c.data[key] = v
	c.mu.Unlock()
	return v
}

func expensive(key string) uint64 {
	h := fnv.New64a()
	deadline := time.Now().Add(200 * time.Microsecond)
	for time.Now().Before(deadline) {
		h.Write([]byte(key))
	}
	return h.Sum64()
}

func handle(ctx context.Context, c *cache, id int) {
	ctx, task := trace.NewTask(ctx, "request")
	defer task.End()
	trace.WithRegion(ctx, "lookup", func() {
		c.get(fmt.Sprintf("user-%d", id))
	})
}

var fixed = flag.Bool("fixed", false, "compute outside the lock")

func main() {
	out := flag.String("o", "trace.out", "trace file to write")
	clients := flag.Int("clients", 12, "concurrent clients")
	dur := flag.Duration("d", 300*time.Millisecond, "how long to run")
	flag.Parse()

	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	if err := trace.Start(f); err != nil {
		log.Fatal(err)
	}

	c := &cache{data: map[string]uint64{}}
	stop := time.Now().Add(*dur)
	var wg sync.WaitGroup
	for i := 0; i < *clients; i++ {
		wg.Add(1)
		go func(client int) {
			defer wg.Done()
			for n := 0; time.Now().Before(stop); n++ {
				// Every key is new, so every request computes under the lock.
				handle(context.Background(), c, client*1_000_000+n)
				time.Sleep(time.Millisecond)
			}
		}(i)
	}
	wg.Wait()

	trace.Stop()
	if err := f.Close(); err != nil {
		log.Fatal(err)
	}
}
