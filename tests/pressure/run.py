"""Run two confirmations per SDK pressure scenario against a source-built peer."""

import argparse
import json
from pathlib import Path
import platform
import subprocess
import sys
import tempfile


HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]


def main():
    baselines = json.loads((HERE / 'baselines.json').read_text())
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--provider', choices=baselines, required=True)
    parser.add_argument('--scenario', choices=list(baselines['codex']))
    parser.add_argument('--candidate-output', type=int,
                        help='Override the low-input output rate for a candidate measurement')
    parser.add_argument('--artifacts', type=Path, required=True)
    args = parser.parse_args()
    if args.candidate_output is not None and (args.scenario != 'output' or args.candidate_output < 1):
        parser.error('--candidate-output requires --scenario output and a positive rate')
    destination = args.artifacts.resolve()
    destination.mkdir(parents=True, exist_ok=True)
    scenarios = baselines[args.provider]
    group = 'native' if args.provider in ('codex', 'claude') else 'stream'
    summary = {'provider': args.provider, 'system': platform.system(), 'machine': platform.machine(),
               'go': subprocess.check_output(['go', 'version'], text=True).strip(), 'rounds': []}
    with tempfile.TemporaryDirectory() as tmp:
        driver = Path(tmp) / 'pressure'
        subprocess.run(['go', 'build', '-o', driver, f'./internal/testsupport/pressure/{group}'],
                       cwd=ROOT, check=True)
        for name in [args.scenario] if args.scenario else scenarios:
            input_rate, output_rate = scenarios[name]
            if args.candidate_output is not None:
                output_rate = args.candidate_output
            hold = 120 if name in ('output', 'input') else 60
            for number in (1, 2):
                directory = destination / f'{name}-{number}'
                directory.mkdir()
                report = directory / 'sessions.json'
                command = [driver, '-provider', args.provider, '-input', str(input_rate),
                           '-output', str(output_rate), '-warmup', '10', '-hold', str(hold),
                           '-report', report]
                print(f'{args.provider} {name} round {number}: {input_rate}/{output_rate} per Session', flush=True)
                with (directory / 'driver.log').open('w') as log:
                    try:
                        status = subprocess.run(command, stdout=log, stderr=subprocess.STDOUT,
                                                cwd=ROOT, timeout=hold + 100).returncode
                    except subprocess.TimeoutExpired:
                        status = 124
                passed = status == 0 and report.is_file() and report.stat().st_size > 0
                summary['rounds'].append(dict(scenario=name, number=number, input_rate=input_rate,
                                               output_rate=output_rate, warmup_s=10, steady_s=hold,
                                               passed=passed, exit_code=status))
                (destination / 'summary.json').write_text(json.dumps(summary, indent=2) + '\n')
                print('PASS' if passed else f'FAIL (exit {status})', flush=True)
    return 0 if all(r['passed'] for r in summary['rounds']) else 1


if __name__ == '__main__':
    sys.exit(main())
