package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

func (check *runner) compare(changes []mutation, withModel bool) error {
	old, existing := check.goTest("existing", mutation{}, nil)
	fresh, replay := check.goTest("replay", mutation{}, nil)
	if old.status != "pass" || fresh.status != "pass" {
		return fmt.Errorf("unmodified Go baseline failed: existing %s, replay %s", old.status, fresh.status)
	}
	var table, summary strings.Builder
	fmt.Fprintln(&table, "case\texisting\treplay\texisting_seconds\treplay_seconds")
	fmt.Fprintf(&table, "M0\t%s\t%s\t%s\t%s\n", old.status, fresh.status, old.seconds, fresh.seconds)
	fmt.Fprintln(&summary, "case\trule\texisting\treplay\ttlc\tlean\texisting_s\treplay_s\ttlc_s")
	counts := map[string]int{}
	var extra []string
	var failures []error
	for _, change := range changes {
		prior, _ := check.goTest("existing", change, existing)
		current, _ := check.goTest("replay", change, replay)
		fmt.Fprintf(&table, "%s\t%s\t%s\t%s\t%s\n", change.ID, prior.status, current.status, prior.seconds, current.seconds)
		if (prior.status != "caught" && prior.status != "missed") || current.status != "caught" {
			failures = append(failures, fmt.Errorf("%s: existing %s, replay %s", change.ID, prior.status, current.status))
		}
		if !withModel {
			continue
		}
		model := check.tlc(change)
		lean := "not-covered"
		if check.audited[check.witness(change.ID)] {
			lean = "witness"
			counts["lean"]++
		} else if len(check.Lean) > 0 {
			failures = append(failures, fmt.Errorf("%s: missing audited Lean witness", change.ID))
		}
		if model.status != "caught" {
			failures = append(failures, fmt.Errorf("%s: TLC %s, expected %s", change.ID, model.status, change.Rule))
		}
		for tool, status := range map[string]string{"existing": prior.status, "replay": current.status, "tlc": model.status} {
			if status == "caught" {
				counts[tool]++
			}
		}
		if prior.status == "missed" && current.status == "caught" && model.status == "caught" {
			extra = append(extra, change.ID)
		}
		fmt.Fprintf(&summary, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", change.ID, change.Rule,
			prior.status, current.status, model.status, lean, prior.seconds, current.seconds, model.seconds)
	}
	maps.Copy(existing, replay)
	restored, _ := check.goTest("restored", mutation{}, existing)
	if restored.status != "pass" {
		failures = append(failures, errors.New("Go restoration failed: "+restored.status))
	}
	failures = append(failures, os.WriteFile(filepath.Join(check.output, "go.tsv"), []byte(table.String()), 0o600))
	if withModel {
		failures = append(failures, os.WriteFile(filepath.Join(check.output, "summary.tsv"), []byte(summary.String()), 0o600))
		fmt.Fprint(check.report, summary.String())
		for _, tool := range []string{"existing", "replay", "tlc"} {
			fmt.Fprintf(check.report, "%s %d/%d ", tool, counts[tool], len(changes))
		}
		if len(check.Lean) > 0 {
			fmt.Fprintf(check.report, "Lean %d/%d supplied witnesses", counts["lean"], len(changes))
		}
		fmt.Fprintf(check.report, "\nIncremental findings %d/%d %s\n", len(extra), len(changes), strings.Join(extra, " "))
	}
	return errors.Join(failures...)
}
