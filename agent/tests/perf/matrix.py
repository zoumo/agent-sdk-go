"""Build pinned SDKs and run one guarded offline macOS Session round at a time."""

import argparse
import contextlib
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import resource
import shutil
import signal
import statistics
import subprocess
import sys
import tempfile
import time

ROOT = Path(__file__).resolve().parents[3]
PERF = Path("agent/tests/perf")
PEER = Path("internal/testsupport/sessionload")
BASE = "71d89ec298925ab0e11589cbc1bab457fe8916e0"
# input/s, facts/s, historical lanes, session ceiling, child ceiling
LIMITS = dict(codex=(180, 450, 4, 40, 1), claude=(210, 525, 8, 16, 16),
              pi=(710, 1775, 7, 16, 16), antigravity=(130, 325, 25, 32, 32))
MIB = 1 << 20
RSS = 4096 * MIB
REPORT = 1024 * MIB
TRAFFIC = 16384 * MIB


def output(*cmd):
    return subprocess.check_output(cmd, cwd=ROOT, text=True).strip()


def save(path, data):
    path.write_text(json.dumps(data, indent=2) + "\n")


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def sources():
    return {str(p.relative_to(ROOT)): digest(p) for d in (PERF, PEER)
            for p in sorted((ROOT / d).glob("*")) if p.suffix in (".go", ".py")}


def replace(path, old, new):
    data = path.read_text()
    if data.count(old) != 1:
        raise ValueError(f"Review the admission hook for {path}")
    path.write_text(data.replace(old, new))


def build(folder, ref, race):
    folder.mkdir(parents=True)
    sha = output("git", "rev-parse", "--verify", ref + "^{commit}")
    binary = folder / "perf.test"
    # Use clean Git objects and the current driver even for SDK refs without it.
    with tempfile.TemporaryDirectory(dir=ROOT) as tmp:
        src = Path(tmp)
        archive = src / "source.tar"
        subprocess.run(["git", "archive", "-o", archive, sha], check=True, cwd=ROOT)
        shutil.unpack_archive(archive, src)
        for d in (PERF, PEER):
            if (src / d).exists():
                shutil.rmtree(src / d)
            shutil.copytree(ROOT / d, src / d)
        queue = src / "internal/queue/queue.go"
        # Under q.mu, after acceptance, before Pop may expose any event.
        admission = "\tq.ch.In() <- accepted"
        if admission not in queue.read_text():
            admission = "\t<-ack"  # SDKs with a separate admission goroutine
        replace(queue, admission + "\n\treturn nil\n}", admission + """
        if PerfAccepted != nil { for _, item := range accepted { PerfAccepted(item.Value) } }
        return nil
}

var PerfAccepted func(any)""")
        run = src / PERF / "run_test.go"
        replace(run, 'import (', 'import (\n "github.com/zoumo/agent-sdk-go/internal/queue"')
        replace(run, 'func install(_ func(agent.Event)) { panic("build with matrix.py") }',
                """func install(observe func(agent.Event)) {
        queue.PerfAccepted = func(v any) { if e,ok:=v.(agent.Event);ok { observe(e) } }
}""")
        cmd = ["go", "test", "-c", "-trimpath", "-mod=readonly", "-buildvcs=false",
               "-o", str(binary), "./agent/tests/perf"]
        if race:
            cmd.insert(2, "-race")
        subprocess.run(cmd, cwd=src, env=dict(os.environ, GOPROXY="off"), check=True)
        save(folder / "build.json", dict(sdk=sha, driver=sources(), instrumented_queue=digest(queue),
             instrumented_test=digest(run), go=output("go", "version"), command=cmd, race=race,
             binary=digest(binary), limits=LIMITS, seed=20261209, GOMAXPROCS=15,
             rss=RSS, report=REPORT, traffic=TRAFFIC, host=output("uname", "-mrs"),
             machine=output("sysctl", "machdep.cpu.brand_string", "hw.ncpu", "hw.memsize")))


def processes():
    rows = {}
    for line in output("ps", "-axo", "pid=,ppid=,pgid=,rss=,time=,%cpu=,comm=").splitlines():
        pid, parent, group, rss, cpu, pct, name = line.split(maxsplit=6)
        seconds = 0
        for part in cpu.split(":"):
            seconds = seconds * 60 + float(part)
        rows[int(pid)] = dict(parent=int(parent), group=int(group), rss=int(rss)*1024,
                              cpu=seconds, pct=float(pct), name=Path(name).name)
    return rows


def other_tests(table, own):
    return [pid for pid, v in table.items() if pid not in own and
            (v["name"].endswith(".test") or v["name"] in ("probe", "pressure"))]


def pressure():
    return int(output("sysctl", "-n", "kern.memorystatus_vm_pressure_level"))


def admit(p, peers):
    n, ir, fr = p["Sessions"], p["Input"], p["Output"]
    _, _, _, sessions, children = LIMITS[p["Provider"]]
    span = p["Warm"] + p["Hold"]
    inputs, facts = n * (span * ir + 2), n * (span * fr + 1)
    frames = inputs + facts * 9 + n * 16
    vm = output("vm_stat")
    available = int(re.search(r"page size of (\d+)", vm)[1]) * sum(
        int(re.search("Pages " + field + r":\s+(\d+)", vm)[1]) for field in ("free", "speculative"))
    table = processes()
    estimate = dict(peers=peers, fd=64+8*peers, fd_limit=resource.getrlimit(resource.RLIMIT_NOFILE)[0],
                    processes=len(table)+peers+16, proc_limit=resource.getrlimit(resource.RLIMIT_NPROC)[0],
                    available=available, pressure=pressure(), overlap=other_tests(table, set()),
                    work=n*(span*(4608*ir+20992*fr)+4096),
                    retained=64*MIB+n*(16*MIB+65536)+2048*inputs+1024*facts+256*frames+n*span*12288,
                    report=65536+n*span*12288+256*inputs+256*facts)
    checks = dict(session_budget=n>sessions, peer_budget=peers>children, validation_limit=n>128,
                  fd_budget=estimate["fd"]>estimate["fd_limit"],
                  process_budget=estimate["processes"]>estimate["proc_limit"],
                  memory_budget=estimate["retained"]>RSS, work_budget=estimate["work"]>TRAFFIC,
                  report_budget=estimate["report"]>REPORT, disk=shutil.disk_usage(p["Dir"]).free<2*REPORT,
                  memory_pressure=estimate["pressure"]!=1 or available<128*MIB, overlap=bool(estimate["overlap"]))
    return estimate, [k for k,v in checks.items() if v]


def owned(table, leader):
    for pid, info in table.items():
        if info["name"]=="perf.test":
            with contextlib.suppress(ProcessLookupError):
                if os.getsid(pid)==leader:
                    yield pid


def monitor(proc, path, timeout, peers):
    start = time.monotonic()
    known = {proc.pid}
    samples, reasons = [], []
    try:
        with (path / "process.jsonl").open("w") as log:
            while proc.poll() is None:
                table = processes()
                known.update(owned(table, proc.pid))
                own = {pid: table[pid] for pid in known if pid in table}
                sample = dict(wall=time.time_ns(), elapsed=time.monotonic()-start, own=own,
                              pressure=pressure(), overlap=other_tests(table, known),
                              background=sum(v["pct"] for pid,v in table.items() if pid not in known))
                samples.append(sample)
                print(json.dumps(sample), file=log, flush=True)
                if sample["elapsed"]>timeout:
                    reasons.append("timeout")
                if sample["pressure"]!=1:
                    reasons.append("memory_pressure")
                if sum(v["rss"] for v in own.values())>RSS:
                    reasons.append("rss_budget")
                if sum(f.stat().st_size for f in path.glob("*") if f.is_file() and f.suffix!=".tmp")>REPORT:
                    reasons.append("report_budget")
                if sample["overlap"]:
                    reasons.append("overlap")
                if len(own)>peers+1:
                    reasons.append("process_budget")
                if reasons:
                    break
                with contextlib.suppress(subprocess.TimeoutExpired):
                    proc.wait(timeout=0.8)
    finally:
        # Claude and ACP create their own process groups. Match this executable
        # and session leader even for peers opened after the previous sample.
        for sig in (signal.SIGTERM, signal.SIGKILL):
            table = processes()
            known.update(owned(table, proc.pid))
            live = list(owned(table, proc.pid))
            if not live:
                break
            if not reasons:
                reasons.append("process_leak")
            for pid in live:
                with contextlib.suppress(ProcessLookupError):
                    os.kill(pid, sig)
            time.sleep(0.3)
            proc.poll()
        proc.wait(timeout=5)
        table = processes()
        if list(owned(table,proc.pid)):
            raise RuntimeError("unreaped peer")
    return samples, reasons


def resources(path, p, samples, pid, peers):
    if not (path / "start.json").exists():
        return {}
    epoch = json.loads((path / "start.json").read_text())["wall"]
    steady = [s for s in samples if p["Warm"] <= (s["wall"]-epoch)/1e9 < p["Warm"]+p["Hold"]]
    if len(steady)<2:
        return {}
    first,last = steady[0],steady[-1]
    elapsed = last["elapsed"]-first["elapsed"]
    data = dict(topology=all(len(s["own"])==peers+1 for s in steady),
                background=statistics.median(s["background"] for s in steady))
    for role in ("driver", "peers"):
        def total(s, key):
            return sum(v[key] for k,v in s["own"].items() if (k==pid)==(role=="driver"))
        data[role+"_cores"] = (total(last,"cpu")-total(first,"cpu"))/elapsed
        data[role+"_peak_mib"] = max(total(s,"rss") for s in samples)/MIB
    return data


def run(folder, provider, mode, n, label, short, wait, subscriptions=0):
    deadline=time.monotonic()+wait
    path = folder / label
    path.mkdir()
    ir,fr,_,_,_ = LIMITS[provider]
    peers = 1 if provider=="codex" else n
    warm,hold = (4,12) if short else (6,25)
    p = dict(Provider=provider, Input=ir, Output=fr, Sessions=n, Mode=mode, Dir=str(path), Warm=warm, Hold=hold)
    if subscriptions:
        p["Subscriptions"] = subscriptions
    estimate, reasons = admit(p, peers)
    while reasons and set(reasons)<={"memory_pressure","overlap"} and time.monotonic()<deadline:
        time.sleep(5)
        estimate,reasons=admit(p,peers)
    summary = dict(config=p, estimate=estimate, reasons=reasons, status="invalid")
    save(path/"request.json", summary)
    if not reasons:
        binary = folder/"perf.test"
        cmd = [binary, "-test.run=^TestMatrix$", "-test.v", f"-test.timeout={warm+hold+40}s"]
        env = dict(SESSION_MATRIX=json.dumps(p), GOMAXPROCS="15", HOME=str(path),
                   PATH="/usr/bin:/bin", GORACE="atexit_sleep_ms=0")
        with (path/"run.log").open("w") as log:
            proc = subprocess.Popen(cmd, env=env, stdout=log, stderr=subprocess.STDOUT, start_new_session=True)
            samples, reasons = monitor(proc,path,warm+hold+42,peers)
        usage = resources(path,p,samples,proc.pid,peers)
        summary.update(exit=proc.returncode,reasons=reasons,resources=usage)
        if (path/"report.json").exists():
            report = json.loads((path/"report.json").read_text())
            rows = report["Results"]
            failures = set(report["Errors"] or [])
            for row in rows:
                failures.update(row["Failures"] or [])
            summary.update(failures=sorted(failures),
                p99={k:max(r["P99MS"][k] for r in rows) for k in rows[0]["P99MS"] if all(k in r["P99MS"] for r in rows)},
                rates=[min(r[d]["OnTime"]/hold for r in rows) for d in ("Input","Output")])
            if "clock" in failures:
                reasons.append("clock")
            if "journal missing" in failures and failures <= {"journal missing","peer_inputs","result_count","peer_underdrive","input_missing","output_missing",
                                         "input_rate","output_rate","input_growth","output_growth",
                                         "peer_samples","receipt_samples","delivery_samples"}:
                reasons.append("journal")
            if not usage.get("topology") and not failures:
                reasons.append("topology")
            if usage.get("background",0)>500:
                reasons.append("host_contention")
            if not reasons:
                summary["status"]="fail" if failures or proc.returncode else "pass"
        elif not reasons:
            summary["status"]="fail"
            reasons.append("early_exit")
        if mode=="drain" and summary["status"]=="pass":
            summary["status"]="diagnostic"
        elif mode!="sdk" and summary["status"]!="pass":
            summary["status"]="invalid"
    save(path/"summary.json",summary)
    print(label,summary["status"],summary["reasons"],summary.get("failures"),summary.get("p99"),flush=True)
    return summary


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path)
    parser.add_argument("--build",metavar="REF")
    parser.add_argument("--race",action="store_true")
    parser.add_argument("--wait", type=int,default=60)
    parser.add_argument("--codex-subscriptions", type=int, choices=[40], default=0,
                        help="diagnostic Codex SDK rounds only (omit for the native default)")
    parser.add_argument("--short",action="store_true")
    parser.add_argument("--round",nargs=4,action="append",metavar=("ADAPTER","MODE","N","LABEL"))
    args=parser.parse_args()
    if args.codex_subscriptions and (not args.round or any(
            (a, m) != ("codex", "sdk") for a, m, _, _ in args.round)):
        parser.error("--codex-subscriptions requires only codex sdk rounds")
    folder=args.folder.resolve()
    if args.build:
        build(folder,args.build,args.race)
    manifest=json.loads((folder/"build.json").read_text())
    if manifest["driver"]!=sources() or manifest["binary"]!=digest(folder/"perf.test"):
        raise ValueError("driver or binary changed")
    ok=True
    with open(__file__, "rb") as lock:
        fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
        for adapter,mode,count,label in args.round or []:
            if mode not in ("sdk","joint","drain") or not 1<=int(count)<=1000 or Path(label).name!=label:
                parser.error("invalid round")
            row=run(folder,adapter,mode,int(count),label,args.short,args.wait,args.codex_subscriptions)
            ok &= row["status"] in ("pass","diagnostic")
    return 0 if ok else 1


if __name__=="__main__":
    sys.exit(main())
