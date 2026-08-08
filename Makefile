# Recipe lines below are indented with TABS. Make requires it — spaces produce
# "missing separator" on every target.

ARTIFACTS := artifacts

.PHONY: test cover capture build clean

test:
	go test -race ./...
	go vet ./...
	@test -z "$$(gofmt -l .)" || { echo "gofmt needs to run on:"; gofmt -l .; exit 1; }

# Coverage is measured on internal/capture ONLY — the code this repository
# authored. internal/backpressurelab is a byte-identical vendored copy, and its
# real-clock no-op methods are unreached by its own (virtual-clock) tests.
# Adding tests there to close that gap would edit the vendored copy, which is
# exactly how a vendored file quietly becomes a private fork.
cover:
	go test -covermode=set -coverprofile=cover.out ./internal/capture/
	go tool cover -func=cover.out | tail -1

# -trimpath IS NOT OPTIONAL. Without it every symbolized frame in a profile
# carries the absolute source path of the machine that built the binary, which
# means a home directory, which means a username — committed to a public
# repository and rendered on a public page. The leak guard in
# internal/capture/leak.go is the check that this flag was actually used.
build:
	go build -trimpath -o bin/capture ./cmd/capture

# capture regenerates every artifact from the committed grid. It runs one child
# process per config, because Go's block and heap profiles accumulate for the
# life of a process and a second config captured in the same one inherits the
# first one's records.
capture: build
	./bin/capture -dir=$(ARTIFACTS)

clean:
	rm -rf bin cover.out
