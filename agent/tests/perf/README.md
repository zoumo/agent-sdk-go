# Offline Session capacity

Run from the SDK root on the reference 15-core, 48 GiB Apple M5 Pro. The
matrix uses synthetic peers only. It never starts installed agents or calls
a model. Normal tests skip load runs.

```sh
mise exec -- go test -count=1 ./agent/tests/perf
mise exec -- go test -race -count=1 ./agent/tests/perf
out=$(mktemp -d)
driver=agent/tests/perf/matrix.py
mise exec -- python3 "$driver" "$out/base" --build 71d89ec298925ab0e11589cbc1bab457fe8916e0
mise exec -- python3 "$driver" "$out/candidate" --build HEAD
mise exec -- python3 "$driver" "$out/base" --round codex joint 40 calibration
mise exec -- python3 "$driver" "$out/base" --round codex drain 40 drain
mise exec -- python3 "$driver" "$out/base" --round codex sdk 4 baseline
mise exec -- python3 agent/tests/perf/assess "$out/base"
SESSION_RECOMPUTE="$out/base/baseline" mise exec -- go test -count=1 -run '^TestRecompute$' ./agent/tests/perf
```

Use a new build directory and a new label for each round. Run one process
at a time. Repeat `--round ADAPTER MODE SESSIONS LABEL` to run serially,
including after a rejected or failing round. The exit code is nonzero for
any failed or invalid round. The default is 6 seconds of warmup and 25
seconds steady. `--short` selects 4 and 12 seconds. `--wait` sets the
maximum seconds to wait for competing tests or memory pressure to clear.
Race builds (`--race`) are diagnostic only.

The builder exports the selected Git tree to temporary storage and copies
these tests and `internal/testsupport/sessionload` into it. A test-only
hook timestamps accepted batches under the queue mutex before Pop can
expose them. Both binaries use this hook. A changed admission site requires
review and the build fails closed. Compare the driver hashes in both
`build.json` files before comparing SDK revisions.

| Adapter | Inputs/s | Results/s | Historical lanes | Target | Session limit | Peer limit |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| codex | 180 | 450 | 4 | 40 | 40 | 1 |
| claude | 210 | 525 | 8 | 80 | 16 | 16 |
| pi | 710 | 1775 | 7 | 70 | 16 | 16 |
| antigravity | 130 | 325 | 25 | 250 | 32 | 32 |

Codex multiplexes all Sessions on one stdio process, so only its session
limit rises above the old native limit of 16. Claude retains 16 children.
Pi and ACP use independent limits from their historical probe ranges.
All rounds retain the 128-session validation ceiling, 16 GiB estimated
traffic, 4 GiB retained metadata and sampled RSS, 1 GiB report budget
and 128 MiB minimum free plus speculative memory. The historical metadata
estimate includes per-frame overhead even though this runner stores only
the final timestamps. Rejection is an unmeasured target. Record the
largest passing joint calibration separately.

The Codex matrix limit of 40 permits testing the native subscription
limit. The SDK defaults to 32 subscriptions. Run the same load with and
without a test-only override in separate rounds. The override applies
only to Codex SDK rounds and leaves all matrix guards in place.

```sh
mise exec -- python3 "$driver" "$out/candidate" --short --round codex sdk 40 native
mise exec -- python3 "$driver" "$out/candidate" --short --codex-subscriptions 40 --round codex sdk 40 raised
mise exec -- python3 agent/tests/perf/assess "$out/candidate"
```

The raised round records `Subscriptions` in its request and summary.
Assessment marks any calibrated pass with that override as diagnostic.
A failure to open a Session can occur before the timed workload begins.
Check `run.log` for the SDK error when there is no report.

## What the modes measure

* `joint` replaces the SDK with a small bidirectional JSON forwarder. It
  uses the same process and pipe counts, schedules, input acknowledgements,
  peer body generation and consumer verification. A failed calibration
  invalidates capacity claims at that load. Check a lower load separately.
* `drain` reads output continuously, still processing input replies. Use
  peer CPU and scheduling delay to separate generation and pipe limits
  from the additional cost of forwarding and verifying. Output is
  unverified and its delivery fields are inapplicable.
* `sdk` uses one public Core. Each Session runs a serial StartOrSteer
  loop against an absolute schedule and drains Events concurrently.
  Overdue slots stay in the plan. The three-second drain runs from the
  common cutoff. Cleanup checks EOF, pending publications, goroutines
  and child processes.

The native workload follows the synthetic tool-result experiment at
658d0199 with seed 20261209. Codex and Claude split the seeded result into
four previews and time delivery from the write of the encoded result.
Pi and ACP retain the historical decimal sequence and repeated-byte format,
independent previews and pre-generation timestamp. Pi still marshals and
decodes RawOutput before observing latency. All four validate the full
4 KiB input, four 2 KiB previews and 8 KiB result. Calibration and SDK
use identical checks. No recorded model traffic is involved.

## Evidence

`request.json` records admission and `process.jsonl` records CPU seconds,
RSS, process topology and competing tests. The round-level `summary.json` applies the
98% gate. Run `assess` on the whole build directory for the final verdict.
It requires 100% of the joint calibration inputs and validated results by
cutoff. It marks SDK rounds above the highest such calibration at matching
rates and durations invalid. Keep all failed attempts, including the raw
round-level verdicts. A competing test, abnormal memory pressure
or steady background median above five cores invalidates the measurement.
Retain invalid evidence and allow at most two further attempts.
`report.json` includes per-Session counts, one-second backlog samples and
nearest-rank percentiles. Each Session's JSON and peer journal use zero-based
array positions for the planned slots and monotonic nanoseconds across
processes. TestRecompute replays timing and verdicts from these files.

Throughput requires 98% of the planned steady slots in each direction
before cutoff. Backlog growth compares medians of the last and first six samples
of cumulative planned minus completed work, with a limit of the larger
of two and 0.5% of the steady plan. Receipt, scheduled-to-peer and delivery
p99 must be strictly below 5, 5 and 10 ms. P99MS includes drained samples
by scheduled position. LegacyP99MS and LegacyInput/LegacyOutput retain
completion-window grouping for Codex and Claude and the old probe timing
for Pi and ACP. Compare only like-for-like rounds. A single pass gives
no confirmed capacity boundary.
