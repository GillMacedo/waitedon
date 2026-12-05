package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/GillMacedo/waitedon/plugin/scripts/internal/trace"
)

// untrusted is an error about the input. It makes waitedon exit 3 with no
// result, whatever --fail-on says.
type untrusted struct{ msg string }

func (e *untrusted) Error() string { return e.msg }

func refuse(format string, args ...any) error {
	return &untrusted{msg: fmt.Sprintf(format, args...)}
}

const traceHeaderPrefix = "go 1."

// failedOutputPrefixes are how the output of a failed command usually
// starts. A trace file that starts like this was overwritten by the
// command's output, or by a shell redirect of it.
var failedOutputPrefixes = []string{
	"go: ", "# ", "FAIL", "--- FAIL", "panic:", "fatal error:", "exit status",
	"ok ", "ok\t", "?   \t", "error", "Error", "ERROR", "signal:", "SIGQUIT",
	"<html", "<!DOCTYPE", "404 ", "page not found", "Could not enable",
	"profile duration exceeds", "curl:",
}

// readTrace checks that path holds a Go execution trace and returns its
// bytes. It never returns a partial result.
func readTrace(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, refuse("%s: no such file", path)
		}
		return nil, refuse("%s: %v", path, err)
	}
	if fi.IsDir() {
		return nil, refuse("%s: is a folder; pass the trace file itself", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, refuse("%s: %v", path, err)
	}
	if len(data) == 0 {
		return nil, refuse("%s: the file is empty. If a command should have written a trace there, it probably failed before it started tracing", path)
	}
	if err := checkHeader(data); err != nil {
		return nil, refuse("%s: %v", path, err)
	}
	return data, nil
}

func checkHeader(data []byte) error {
	if bytes.HasPrefix(data, []byte(traceHeaderPrefix)) {
		end := bytes.IndexByte(data, 0)
		if end > 0 && end < 32 && bytes.HasSuffix(data[:end], []byte(" trace")) {
			return nil
		}
	}
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		return errors.New("is gzip-compressed, which is how pprof profiles are stored, not a Go execution trace. waitedon reads the files written by runtime/trace, go test -trace, /debug/pprof/trace or a trace.FlightRecorder")
	}
	first := firstLine(data)
	if looksText(data) {
		for _, p := range failedOutputPrefixes {
			if strings.HasPrefix(first, p) {
				return fmt.Errorf("starts like the output of a failed command, not a Go execution trace: %q. Run the command that writes the trace again and check that it succeeds", first)
			}
		}
		return fmt.Errorf("is text, not a Go execution trace: %q", first)
	}
	return errors.New("is not a Go execution trace: it doesn't start with the \"go 1.N trace\" header")
}

func firstLine(data []byte) string {
	n := len(data)
	if n > 200 {
		n = 200
	}
	line := string(data[:n])
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = line[:i]
	}
	if !utf8.ValidString(line) {
		line = strings.ToValidUTF8(line, "?")
	}
	if len(data) > 200 && len(line) == 200 {
		line += "..."
	}
	return line
}

// looksText reports whether the first bytes are printable text.
func looksText(data []byte) bool {
	n := len(data)
	if n > 512 {
		n = 512
	}
	if n == 0 {
		return false
	}
	bad := 0
	for _, c := range data[:n] {
		if c == '\n' || c == '\r' || c == '\t' || (c >= 0x20 && c < 0x7f) || c >= 0x80 {
			continue
		}
		bad++
	}
	return bad == 0
}

// parseTrace reads every event of the trace and feeds it to the analyzer.
// Any parse error refuses the whole trace: a trace that is cut off or
// corrupt in the middle can't tell where the time went.
func parseTrace(path string, data []byte, a *analyzer) error {
	r, err := trace.NewReader(bytes.NewReader(data))
	if err != nil {
		return refuse("%s: %v", path, err)
	}
	for {
		ev, err := r.ReadEvent()
		if err == io.EOF {
			break
		}
		if err != nil {
			return refuse("%s: can't read the trace: %v. The file may be cut off or corrupt: copy or capture it again", path, err)
		}
		a.event(&ev)
	}
	return nil
}
