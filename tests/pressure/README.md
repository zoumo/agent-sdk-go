# Session pressure checks

Run one adapter from the SDK checkout with the repository Go toolchain. Use a fresh output directory for each invocation.

```sh
mise exec -- python3 tests/pressure/run.py --provider codex --artifacts /tmp/pressure-codex
```

`baselines.json` supplies the scheduled inputs and complete outputs per second for **each of two concurrent Sessions**. Each adapter runs an output-heavy, input-heavy and three mixed scenarios. Both rounds of each scenario must pass. Warmup lasts 10 seconds. The input-heavy and output-heavy steady windows last 120 seconds, and each mixed window lasts 60 seconds. Each scheduled input carries 4 KiB. A complete result carries 8 KiB and is accompanied by four separate 2 KiB previews.

The program launches the actual public SDK adapter against synthetic native protocol peers. Codex shares one stdio peer between its two Sessions. The other adapters launch a peer per Session. Every input and complete output includes the Session identity and sequence, and the reader checks the bodies and preview order. Each Session must reach at least 98% of both scheduled rates in the steady window and deliver the full sequences by shutdown. Receipt and scheduled-input-to-peer p99 must each stay below 5 ms. Complete-output p99 must stay below 10 ms. Codex and Claude stamp the encoded fact at the write boundary. Pi and Antigravity stamp the body before encoding. The driver also checks backlog growth, session close and public EOF.

The PR workflow runs each adapter on its own GitHub-hosted Ubuntu 24.04 x86-64 runner. See the per-round driver log and `sessions.json` in the job artifacts. Historical numbers in `reference/` were measured on a shared M5 Pro. Runner hardware, toolchain and driver overhead affect capacity. The source-built CI driver uses compact peer summaries and public read counts. The historical Codex and Claude harness also recorded individual native frames and internal publication timestamps.

To test a candidate without changing the committed rate, select the output-heavy scenario and set its candidate rate.

```sh
mise exec -- python3 tests/pressure/run.py --provider codex --scenario output --candidate-output 1000 --artifacts /tmp/pressure-codex-1000
```

To run that candidate on the same Linux runner as PR checks, dispatch **SDK checks** for the branch and set `pressure_codex_output` to `1000`. An ordinary pull request always uses the committed rates for all four adapters.
