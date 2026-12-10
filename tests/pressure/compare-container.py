"""One-time same-runner comparison of Docker and direct execution."""

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile


CGROUP_DRIVER = """
set -eu
mode=$1
evidence=$2
shift 2
path=$(awk -F: '$1 == 0 { print $3 }' /proc/self/cgroup)
test -n "$path"
root="/sys/fs/cgroup$path"
if [ "$mode" != host-full ]; then
    read -r quota period < "$root/cpu.max"
    test "$quota" -eq "$((2 * period))"
    test "$(cat "$root/memory.max")" -eq 4294967296
    test "$(cat "$root/memory.swap.max")" -eq 0
fi
{
    printf 'process cgroup: %s\n' "$path"
    while [ -n "$path" ]; do
        printf '\n%s\n' "$path"
        for name in cpu.max cpuset.cpus.effective memory.max memory.swap.max; do
            file="/sys/fs/cgroup$path/$name"
            if [ -r "$file" ]; then
                printf '%s: ' "$name"
                cat "$file"
            fi
        done
        if [ "$path" = / ]; then break; fi
        path=${path%/*}
        path=${path:-/}
    done
} > "$evidence/effective-limits.txt"
status=0
"$@" || status=$?
for field in cpu.max cpu.stat memory.max memory.swap.max memory.peak memory.events; do
    if [ -r "$root/$field" ]; then
        printf '%s\n' "$field"
        cat "$root/$field"
    fi
done > "$evidence/cgroup.txt"
if [ "$mode" != host-full ]; then
    awk '$1 ~ /^oom(_kill)?$/ && $2 > 0 { failed = 1 } END { exit failed }' "$root/memory.events"
fi
exit "$status"
"""


def run(mode, driver, evidence, args):
    if mode == 'docker':
        command = [
            'docker', 'run', '--rm', '--network', 'none', '--cpus', '2', '--memory', '4g',
            '--memory-swap', '4g', '--user', f'{os.getuid()}:{os.getgid()}', '--env', 'HOME=/tmp',
            '--volume', f'{driver.parent}:/bench:ro', '--volume', f'{evidence}:/evidence',
            'ubuntu:24.04', '/bin/sh', '-c', CGROUP_DRIVER, 'pressure', mode, '/evidence',
            '/bench/pressure', *args, '-report', '/evidence/sessions.json',
        ]
    else:
        command = ['/bin/sh', '-c', CGROUP_DRIVER, 'pressure', mode, str(evidence),
                   str(driver), *args, '-report', str(evidence / 'sessions.json')]
        if mode == 'host-2c4g':
            command = ['sudo', '-n', 'systemd-run', '--wait', '--pipe', '--collect',
                       '--quiet', f'--uid={os.getuid()}', f'--gid={os.getgid()}',
                       '--setenv=HOME=/tmp', '--property=CPUQuota=200%', '--property=MemoryMax=4G',
                       '--property=MemorySwapMax=0', *command]
        else:
            command = ['env', 'HOME=/tmp', *command]
    with (evidence / 'driver.log').open('w') as log:
        return subprocess.run(command, stdout=log, stderr=subprocess.STDOUT).returncode


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--provider', required=True)
    parser.add_argument('--output', type=int, required=True)
    parser.add_argument('--artifacts', type=Path, required=True)
    options = parser.parse_args()
    summary = {'provider': options.provider, 'rounds': []}
    modes = ('docker', 'host-2c4g', 'host-full')
    with tempfile.TemporaryDirectory(prefix='compare-pressure-') as temporary:
        driver = Path(temporary) / 'pressure'
        subprocess.run(['go', 'build', '-o', driver, './internal/testsupport/pressure'], check=True)
        for number, sequence in enumerate((modes, tuple(reversed(modes))), 1):
            for mode in sequence:
                evidence = options.artifacts / f'{mode}-{number}'
                evidence.mkdir(parents=True)
                args = ['-provider', options.provider, '-input', '1', '-output', str(options.output),
                        '-warmup', '10', '-hold', '120', '-input-p99-ms', '10', '-output-p99-ms', '20']
                status = run(mode, driver, evidence, args)
                passed = status == 0 and (evidence / 'sessions.json').is_file()
                print(f'{options.provider} {mode} round {number} at 1/{options.output}: {passed} ({status})', flush=True)
                summary['rounds'].append(dict(scenario=mode, number=number, input_rate=1,
                                               output_rate=options.output, warmup_s=10, steady_s=120,
                                               passed=passed, exit_code=status))
                (options.artifacts / 'summary.json').write_text(json.dumps(summary, indent=2) + '\n')
    return 0 if all(r['passed'] for r in summary['rounds']) else 1


if __name__ == '__main__':
    sys.exit(main())
