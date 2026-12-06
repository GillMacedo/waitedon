//go:build go1.25

// Command flightrecorder records a small, completed request workload using
// runtime/trace.FlightRecorder (Go 1.25 or newer).
//
//	go run -trimpath ./examples/flightrecorder -o tests/testdata/flightrecorder.out
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"runtime/trace"
	"time"
)

func request() {
	_, task := trace.NewTask(context.Background(), "flight-request")
	defer task.End()
	done := make(chan struct{})
	go func() {
		time.Sleep(30 * time.Millisecond)
		close(done)
	}()
	<-done
}

func record(path string) error {
	recorder := trace.NewFlightRecorder(trace.FlightRecorderConfig{MinAge: time.Second})
	if err := recorder.Start(); err != nil {
		return err
	}
	defer recorder.Stop()
	for i := 0; i < 4; i++ {
		request()
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if _, err := recorder.WriteTo(f); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func main() {
	out := flag.String("o", "flightrecorder.out", "snapshot file to write")
	flag.Parse()
	if err := record(*out); err != nil {
		log.Fatal(err)
	}
}
