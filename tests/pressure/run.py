"""Run two confirmations per SDK pressure scenario against a source-built peer."""

import argparse
import json
import os
from pathlib import Path
import platform
import subprocess
import sys
import tempfile


HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
CI_OUTPUT_RATES = {'codex': 900, 'claude': 200, 'antigravity': 300, 'pi': 2500}

LIMITED_DRIVER = """
set -eu
root=/sys/fs/cgroup
read -r quota period < "$root/cpu.max"
test "$quota" -eq "$((2 * period))"
test "$(cat "$root/memory.max")" -eq 4294967296
test "$(cat "$root/memory.swap.max")" -eq 0
status=0
/bench/pressure "$@" || status=$?
for field in cpu.max cpu.stat memory.max memory.swap.max memory.peak memory.events; do
    printf '%s\\n' "$field"
    cat "$root/$field"
done > /evidence/cgroup.txt
awk '$1 ~ /^oom(_kill)?$/ && $2 > 0 { failed = 1 } END { exit failed }' "$root/memory.events"
exit "$status"
"""


def run_round(driver, directory, arguments, hold, limited):
    report = directory / 'sessions.json'
    command = [driver, *arguments, '-report', report]
    cidfile = directory / 'container.cid'
    if limited:
        command = [
            'docker', 'run', '--rm', '--cidfile', cidfile, '--network', 'none',
            '--cpus', '2', '--memory', '4g', '--memory-swap', '4g',
            '--user', f'{os.getuid()}:{os.getgid()}', '--env', 'HOME=/tmp',
            '--volume', f'{driver.parent}:/bench:ro', '--volume', f'{directory}:/evidence',
            'ubuntu:24.04', '/bin/sh', '-c', LIMITED_DRIVER, 'pressure',
            *arguments, '-report', '/evidence/sessions.json',
            '-input-p99-ms', '10', '-output-p99-ms', '20',
        ]
    with (directory / 'driver.log').open('w') as log:
        try:
            status = subprocess.run(command, stdout=log, stderr=subprocess.STDOUT,
                                    cwd=ROOT, timeout=hold + 100).returncode
        except subprocess.TimeoutExpired:
            if cidfile.is_file():
                subprocess.run(['docker', 'rm', '-f', cidfile.read_text().strip()],
                               stdout=log, stderr=subprocess.STDOUT, check=False, timeout=15)
            status = 124
    return status, report


def main():
    baselines = json.loads((HERE / 'baselines.json').read_text())
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--provider', choices=baselines, required=True)
    parser.add_argument('--scenario', choices=list(baselines['codex']))
    parser.add_argument('--candidate-output', type=int,
                        help='Override the low-input output rate for a candidate measurement')
    parser.add_argument('--ci-2c4g', action='store_true',
                        help='Run the Linux 2 CPU, 4 GiB low-input calibration in Docker')
    parser.add_argument('--artifacts', type=Path, required=True)
    args = parser.parse_args()
    if args.candidate_output is not None and (args.scenario != 'output' or args.candidate_output < 1):
        parser.error('--candidate-output requires --scenario output and a positive rate')
    if args.ci_2c4g and args.scenario not in (None, 'output'):
        parser.error('--ci-2c4g applies to the output scenario')
    destination = args.artifacts.resolve()
    destination.mkdir(parents=True, exist_ok=True)
    scenarios = baselines[args.provider]
    summary = {'provider': args.provider, 'system': platform.system(), 'machine': platform.machine(),
               'go': subprocess.check_output(['go', 'version'], text=True).strip(), 'rounds': []}
    if args.ci_2c4g:
        summary['limits'] = dict(cpu=2, memory_bytes=4 * 1024**3, swap_bytes=0,
                                 p99_ms=[10, 10, 20])
    with tempfile.TemporaryDirectory() as tmp:
        driver = Path(tmp) / 'pressure'
        subprocess.run(['go', 'build', '-o', driver, './internal/testsupport/pressure'],
                       cwd=ROOT, check=True)
        selected = ['output'] if args.ci_2c4g else ([args.scenario] if args.scenario else scenarios)
        for name in selected:
            input_rate, output_rate = scenarios[name]
            if args.ci_2c4g:
                output_rate = CI_OUTPUT_RATES[args.provider]
            if args.candidate_output is not None:
                output_rate = args.candidate_output
            hold = 120 if name in ('output', 'input') else 60
            for number in (1, 2):
                directory = destination / f'{name}-{number}'
                directory.mkdir()
                arguments = ['-provider', args.provider, '-input', str(input_rate),
                             '-output', str(output_rate), '-warmup', '10', '-hold', str(hold)]
                print(f'{args.provider} {name} round {number}: {input_rate}/{output_rate} per Session', flush=True)
                status, report = run_round(driver, directory, arguments, hold, args.ci_2c4g)
                passed = status == 0 and report.is_file() and report.stat().st_size > 0
                summary['rounds'].append(dict(scenario=name, number=number, input_rate=input_rate,
                                               output_rate=output_rate, warmup_s=10, steady_s=hold,
                                               passed=passed, exit_code=status))
                (destination / 'summary.json').write_text(json.dumps(summary, indent=2) + '\n')
                print('PASS' if passed else f'FAIL (exit {status})', flush=True)
    return 0 if all(r['passed'] for r in summary['rounds']) else 1


if __name__ == '__main__':
    sys.exit(main())
