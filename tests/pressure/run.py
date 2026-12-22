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

GROUPS = {
    'input-output': ('input', 'output'),
    'mixed': ('mixed10', 'mixed50', 'ratio'),
}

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
            '--volume', f'{driver}:/bench/pressure:ro', '--volume', f'{directory}:/evidence',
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
                try:
                    subprocess.run(['docker', 'rm', '-f', cidfile.read_text().strip()],
                                   stdout=log, stderr=subprocess.STDOUT, check=False, timeout=15)
                except subprocess.TimeoutExpired as error:
                    print(error, file=log)
            status = 124
    return status, report


def validate_driver(driver):
    if not driver.is_file() or not os.access(driver, os.X_OK):
        raise ValueError(f'expected an executable pressure driver at {driver}')
    info = json.loads(subprocess.check_output(['go', 'version', '-m', '-json', driver], cwd=ROOT))
    settings = {item['Key']: item.get('Value', '') for item in info['Settings']}
    version, system, arch = subprocess.check_output(
        ['go', 'env', 'GOVERSION', 'GOOS', 'GOARCH'], cwd=ROOT, text=True).splitlines()
    revision = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=ROOT, text=True).strip()
    if (info['Path'] != 'github.com/zoumo/agent-sdk-go/internal/testsupport/pressure'
            or info['GoVersion'] != version or settings.get('GOOS') != system
            or settings.get('GOARCH') != arch or settings.get('vcs.revision') != revision
            or settings.get('vcs.modified') != 'false' or settings.get('-race') == 'true'):
        raise ValueError(f'{driver} must be a clean normal pressure build for {revision} ({version} {system}/{arch})')


def main():
    baselines = json.loads((HERE / 'baselines.json').read_text())
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--provider', choices=baselines, required=True)
    selection = parser.add_mutually_exclusive_group()
    selection.add_argument('--scenario', choices=list(baselines['codex']))
    selection.add_argument('--group', choices=GROUPS)
    parser.add_argument('--driver', type=Path, help='Reuse a pressure executable built from a clean HEAD')
    parser.add_argument('--candidate-output', type=int,
                        help='Override the low-input output rate for a candidate measurement')
    parser.add_argument('--ci-2c4g', action='store_true',
                        help='Run the Linux 2 CPU, 4 GiB regression loads in Docker')
    parser.add_argument('--artifacts', type=Path, required=True)
    args = parser.parse_args()
    if args.candidate_output is not None and (args.scenario != 'output' or args.candidate_output < 1):
        parser.error('--candidate-output requires --scenario output and a positive rate')
    destination = args.artifacts.resolve()
    destination.mkdir(parents=True, exist_ok=True)
    if args.ci_2c4g:
        baselines = json.loads((HERE / 'ci-2c4g.json').read_text())
    scenarios = baselines[args.provider]
    summary = {'provider': args.provider, 'system': platform.system(), 'machine': platform.machine(),
               'go': subprocess.check_output(['go', 'version'], text=True).strip(), 'rounds': []}
    if args.ci_2c4g:
        summary['limits'] = dict(cpu=2, memory_bytes=4 * 1024**3, swap_bytes=0,
                                 p99_ms=[10, 10, 20])
    with tempfile.TemporaryDirectory() as tmp:
        if args.driver:
            driver = args.driver.resolve()
            validate_driver(driver)
        else:
            driver = Path(tmp) / 'pressure'
            subprocess.run(['go', 'build', '-o', driver, './internal/testsupport/pressure'],
                           cwd=ROOT, check=True)
        selected = [args.scenario] if args.scenario else GROUPS.get(args.group, scenarios)
        for name in selected:
            input_rate, output_rate = scenarios[name]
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
