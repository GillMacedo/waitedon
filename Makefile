.PHONY: test lint demo traces

test:
	test -z "$$(gofmt -l plugin tests examples)"
	go vet ./...
	go test -race ./...

lint:
	claude plugin validate ./plugin --strict
	claude plugin validate . --strict

# The lockwait, starved and allocs examples have findings on purpose, so
# exit 1 is expected. The fixed example must exit 0, and the trace of a
# test run that panicked must exit 3. The binary is built first because
# go run turns every failing exit code into 1.
demo:
	go build -o waitedon ./plugin/scripts
	./waitedon examples/lockwait/trace.out || test $$? -eq 1
	./waitedon examples/lockwait/fixed.out
	./waitedon examples/starved/trace.out || test $$? -eq 1
	./waitedon examples/allocs/trace.out || test $$? -eq 1
	./waitedon tests/testdata/go1.27/panic.out || test $$? -eq 3

# Writes the example traces again. The numbers depend on the machine, so
# the README's example output changes with them.
traces:
	go run -trimpath ./examples/lockwait -o examples/lockwait/trace.out
	go run -trimpath ./examples/lockwait -fixed -o examples/lockwait/fixed.out
	go run -trimpath ./examples/starved -o examples/starved/trace.out
	go run -trimpath ./examples/allocs -d 100ms -o examples/allocs/trace.out
