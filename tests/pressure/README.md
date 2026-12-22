# Session pressure checks

Run one adapter from the SDK checkout with the repository Go toolchain. Use a fresh output directory for each invocation.

```sh
mise exec -- python3 tests/pressure/run.py --provider codex --artifacts /tmp/pressure-codex
```

`baselines.json` supplies the scheduled inputs and complete outputs per second for **each of two concurrent Sessions**. Each adapter runs an output-heavy, input-heavy and three mixed scenarios. Both rounds of each scenario must pass. Warmup lasts 10 seconds. The input-heavy and output-heavy steady windows last 120 seconds, and each mixed window lasts 60 seconds. Each scheduled input carries 4 KiB. A complete result carries 8 KiB and is accompanied by four separate 2 KiB previews.

The program launches the actual public SDK adapter against synthetic native protocol peers. Codex shares one stdio peer between its two Sessions. The other adapters launch a peer per Session. Every input and complete output includes the Session identity and sequence, and the reader checks the bodies and preview order. Each Session must reach at least 98% of both scheduled rates in the steady window and deliver the full sequences by shutdown. Receipt and scheduled-input-to-peer p99 must each stay below 5 ms. Complete-output p99 must stay below 10 ms. Codex and Claude stamp the encoded fact at the write boundary. Pi and Antigravity stamp the body before encoding. The driver also checks backlog growth, session close and public EOF.

The PR workflow takes its fixed rates from `ci-2c4g.json` and runs two jobs per adapter on GitHub-hosted Ubuntu 26.04 x86-64. The jobs reuse the same run’s pressure driver. Each job runs its scenarios serially, even after a failed measurement. Each round runs both Sessions in a network-isolated Ubuntu 24.04 Docker container with a shared 2-vCPU quota, 4 GiB of memory and no swap. The container checks its cgroup settings before starting. The two input p99 limits are 10 ms and the complete-output p99 limit is 20 ms. Every scenario must pass both rounds for the required `ubuntu-24.04 / checks` check to pass. The check keeps its existing name for the branch ruleset.

The job archives `sessions.json`, `driver.log`, `cgroup.txt` and `environment.txt`. Two extra input metrics split the scheduled delay at the start of submission preparation. The end-to-end gates still apply. To confirm a rate locally, use `--ci-2c4g` on a Linux Docker host and select one scenario with `--scenario` or a CI group with `--group input-output` (input, output) or `--group mixed` (mixed10, mixed50, ratio). Omit both to run all scenarios. The runner builds once locally unless you supply `--driver PATH` for a normal build from HEAD with `vcs.modified=false` with the same Go version and platform.

Historical numbers in `reference/` were measured on a shared M5 Pro. Runner hardware, toolchain and driver overhead affect capacity. The source-built CI driver uses compact peer summaries and public read counts. The historical Codex and Claude harness also recorded individual native frames and internal publication timestamps.

To test a candidate without changing the committed rate, select the output-heavy scenario and set its candidate rate.

```sh
mise exec -- python3 tests/pressure/run.py --provider codex --scenario output --candidate-output 1000 --artifacts /tmp/pressure-codex-1000
```

To run that candidate on the same Linux runner and resource profile as PR checks, dispatch **SDK checks** for the branch and set `pressure_codex_output` to `1000`. The workflow adds a separate candidate job and still runs the full baseline matrix.
