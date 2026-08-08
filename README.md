# pprof-lab

Recorded Go profiles of a bounded queue under overload, captured by a committed
harness so every figure can be regenerated rather than taken on trust.

This is the capture side of the Pigfox pprof-lab demo. It runs a queue
simulation across a fixed grid of configurations, profiles each one, and writes a
compact JSON call tree per profile.

## What this found

The obvious instrument reports almost nothing here, and that is the interesting
part rather than a problem to work around.

**The CPU profile is nearly empty, by construction.** The simulation's workers
sleep for their service time rather than spinning, so the work is off-CPU. A
five-second run yields on the order of 100–300 ms of on-CPU time across a few
dozen samples. There is no configuration in the grid that changes this, because
there is no CPU-bound path in the code being profiled. Two trees built from
twenty-odd samples each cannot be meaningfully diffed, and a flame graph of one
is a picture of the Go scheduler.

**The block profile sees exactly what the CPU profile cannot.** It measures time
spent blocked on a synchronization primitive, which is what backpressure *is*.
Under the blocking policy the producer's wait on a full queue arrives as a named
application frame:

```
(*Lab).produce → (*Lab).offer → (*Lab).park → sync.(*Cond).Wait
```

and under either drop policy that path is **absent**, because the producer never
waits. That presence-and-absence is the whole comparison.

**Two independent instruments agree.** The delay the block profile attributes to
that path, and the stall time the simulation counts for itself, are measured by
completely separate mechanisms. Across the committed grid they agree to within a
fraction of a percent, and `TestTheBlockProfileSeesWhatTheCPUProfileCannot`
asserts it on every capture:

| config | policy | offered | completed | shed | stall (counter) | stall (profile) |
|---|---|---:|---:|---:|---:|---:|
| baseline-below-capacity | block | 146 | 145 | 0 | 0.000 s | 0.000 s |
| overload-block | block | 447 | 392 | 0 | 3.120 s | 3.138 s |
| overload-drop-newest | drop-newest | 1200 | 392 | 754 | 0.000 s | 0.000 s |
| overload-drop-oldest | drop-oldest | 1190 | 392 | 744 | 0.000 s | 0.000 s |
| sweep-workers-1 | block | 245 | 193 | 0 | 3.962 s | 3.960 s |
| sweep-workers-2 | block | 443 | 390 | 0 | 3.152 s | 3.152 s |
| sweep-workers-4 | block | 830 | 776 | 0 | 1.547 s | 1.541 s |
| sweep-workers-8 | block | 1198 | 1192 | 0 | 0.000 s | 0.000 s |

All three overload policies complete **exactly 392** messages. The policy decides
who pays for the overload, not how much work gets done.

Measured on 8 logical CPUs, x86-64 Linux, Go 1.26.5. Every artifact carries its
own environment; the table above is one capture, not a claim about your machine.

## Two things that will catch anyone doing this

**Block and heap profiles are cumulative for the life of the process.**
`runtime.SetBlockProfileRate` starts recording and nothing clears what has been
recorded, so capturing two configs in one process gives the second one the
first's records added to its own. Measured while building this: two policies in
one process reported an identical 2.39 s in the first policy's stall frame under
*both*, and the profile total grew from 4.84 s to 9.57 s instead of being
replaced. The second tree was not obviously wrong. It was plausible, and wrong.
`cmd/capture` therefore re-executes itself once per grid entry.

**The producer has a ceiling, so "overload" is not whatever you asked for.** The
first version of the grid requested 600/s against a 400/s pool and captured an
artifact labelled *overload* that recorded zero stalls and zero shed messages.
The producer sleeps between arrivals with a one-millisecond minimum tick, so with
timer overshoot and scheduler contention it tops out around 300–460 messages a
second regardless of the rate requested — a pool at 400/s sits right on that
boundary and the same config stalled 395 times in one run and not at all in the
next. The grid now makes the pool slow rather than the producer fast, so every
overload row is saturated structurally.
`TestOverloadRowsAreActuallyOverloaded` pins it at the config level.

## Layout

```
cmd/capture/            the driver: one child process per grid entry
internal/capture/       the grid, the profile→JSON converter, the leak guard
internal/backpressurelab/  the simulation being profiled — a vendored copy
artifacts/              the committed captures, one JSON per config, plus a manifest
```

## The vendored simulation

`internal/backpressurelab/` is a **copy**, not a dependency. It is byte-identical
to `internal/backpressurelab/` in the pigfox2 repository, minus `view.go` and
`view_test.go`, which are that site's page model and have nothing to do with the
simulation. Its own tests come with it and run here.

It is copied rather than imported because a demo repository depending on another
demo repository is a coupling neither one needs; a fix then has to land in a
release and a bump instead of in a file. The cost is that the copy can drift, and
that cost is real — at the time of vendoring, `lab_test.go` in the standalone
`backpressure-lab` repository had already fallen behind the site's copy, which
carried a goroutine-leak-guard fix the public one did not. The copy here was
taken from the site's, which was the newer of the two.

## Artifacts

Nine files, about 73 KB in total: one per grid entry plus `manifest.json`. The
page reads these and never a raw pprof profile, so it needs no profile parser.

Raw `.pb.gz` profiles are **not** committed. They would add several hundred
kilobytes to a repository's permanent history to serve a use nobody has — the
JSON carries every number the page renders, and anyone wanting a raw profile can
produce one with `make capture` in about forty seconds.

## No paths, ever

A Go profile carries source file paths by default, and on a normal build those
are absolute paths on the machine that compiled the binary — a home directory,
and therefore a username. That is a disclosure, and git history is permanent.

Three things keep it out, and the third checks the first two:

1. the capture binary is built with `-trimpath`;
2. the converter emits **function names only** — never a filename or a line
   number, so there is no field for a path to travel in;
3. `internal/capture/leak.go` scans for absolute paths, home directories, module
   cache paths, toolchain paths, this machine's hostname and the invoking
   username — once inside `Write`, *before* an artifact reaches disk, and again
   as a test over everything committed.

The test refuses a vacuous pass: it asserts on the number of files and bytes it
actually read before it trusts a clean verdict, because a scan that read nothing
reports no leaks and looks exactly like success.

What this proves is bounded and worth stating: no artifact contains a path or a
machine identifier. It does not prove the artifacts are free of every conceivable
identifier, which no scanner can.

## Running it

```sh
make test      # go test -race, go vet, gofmt
make cover     # 100% of statements in internal/capture
make capture   # regenerate every artifact — 8 configs, 5s each, ~40s total
```

## License

MIT, Pigfox LLC. See [LICENSE](LICENSE).
