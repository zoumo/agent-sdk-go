package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDiscovery(test *testing.T) {
	test.Chdir("../../..")
	cases, err := discover("corelease")
	require.NoError(test, err)
	require.Len(test, cases, 1)
	spec := cases[0]
	assert.Equal(test, "corelease", spec.ID)
	assert.Len(test, spec.Rules, 4)
	assert.Len(test, spec.Witnesses, 7)
	assert.Len(test, spec.Tests, 9)
	assert.Len(test, spec.Lean, 6)
	assert.Len(test, spec.Mutations, 6)
	_, err = discover("unknown")
	assert.ErrorContains(test, err, "unknown case")
	original, err := os.ReadFile("verification/corelease/manifest.toml")
	require.NoError(test, err)
	test.Chdir(test.TempDir())
	require.NoError(test, os.MkdirAll("verification/cmd", 0o700))
	_, err = discover("")
	assert.ErrorContains(test, err, "missing required case corelease")
	require.NoError(test, os.Mkdir("verification/corelease", 0o700))
	_, err = discover("")
	assert.ErrorContains(test, err, "manifest.toml")
	for _, scenario := range []struct{ name, data, want string }{
		{"syntax", "[", "toml"},
		{"unknown field", "other = true\n" + string(original), "other"},
		{"mismatched ID", `id = "other"`, "directory ID"},
		{"no audit", strings.Replace(string(original), "lean = [", "lean = []\n# [", 1), "Lean targets"},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			require.NoError(test, os.WriteFile("verification/corelease/manifest.toml", []byte(scenario.data), 0o600))
			_, err := discover("")
			assert.ErrorContains(test, err, scenario.want)
		})
	}
}

func TestPinnedTools(test *testing.T) {
	test.Chdir("../../..")
	check := runner{manifest: manifest{ID: "corelease", Module: "CoreLease"}, temp: test.TempDir()}
	test.Setenv("TLA2TOOLS", "")
	assert.ErrorContains(test, check.prepareModel(), "TLA2TOOLS")
	test.Setenv("TLA2TOOLS", filepath.Join(check.temp, "missing.jar"))
	assert.ErrorIs(test, check.prepareModel(), os.ErrNotExist)
	test.Setenv("TLA2TOOLS", "verification/tla2tools.sha256")
	assert.ErrorContains(test, check.prepareModel(), "checksum mismatch")
	test.Setenv("LEAN_SYSROOT", "")
	assert.ErrorContains(test, check.audit(), "LEAN_SYSROOT")
}

func TestSourceReview(test *testing.T) {
	test.Chdir(test.TempDir())
	require.NoError(test, os.Mkdir("pkg", 0o700))
	const digest = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	spec := manifest{
		Directories: []string{"pkg"}, Files: []string{"adapter.go"},
		Sources: map[string]string{"pkg/core.go": digest, "adapter.go": digest},
	}
	for _, path := range []string{"pkg/core.go", "adapter.go", "pkg/core_test.go"} {
		require.NoError(test, os.WriteFile(path, []byte("abc"), 0o600))
	}
	require.NoError(test, spec.review())
	require.NoError(test, os.Rename("pkg/core.go", "pkg/moved.go"))
	require.NoError(test, os.WriteFile("adapter.go", []byte("changed"), 0o600))
	err := spec.review()
	assert.ErrorContains(test, err, "missing pkg/core.go")
	assert.ErrorContains(test, err, "added pkg/moved.go")
	assert.ErrorContains(test, err, "changed adapter.go")
	assert.Equal(test, digest, spec.Sources["adapter.go"])
}

func TestEvidenceDirectory(test *testing.T) {
	base := test.TempDir()
	root := filepath.Join(base, "checkout")
	require.NoError(test, os.Mkdir(root, 0o700))
	test.Chdir(root)
	_, err := evidence("inside")
	assert.ErrorContains(test, err, "outside")
	path, err := evidence(filepath.Join(base, "logs"))
	require.NoError(test, err)
	_, err = evidence(path)
	assert.ErrorIs(test, err, os.ErrExist)
}

func TestTLCVerdicts(test *testing.T) {
	const complete = "Model checking completed. No error has been found.\n1014 distinct states found, 0 states left on queue."
	const violation = "Error: Invariant Busy is violated."
	const trace = violation + "\nState 2: <Reserve line 4>\nState 3: <Stop line 5>"
	for _, scenario := range []struct {
		name     string
		out      result
		expected string
		want     string
	}{
		{"complete", result{text: complete}, "", "pass"},
		{"empty", result{}, "", "tool-error"},
		{"unfinished", result{text: strings.Replace(complete, "0 states", "1 states", 1)}, "", "incomplete"},
		{"zero states", result{text: strings.Replace(complete, "1014", "0", 1)}, "", "incomplete"},
		{"missed", result{text: complete}, "Busy", "missed"},
		{"wrong rule", result{text: trace, code: 12}, "Other", "unexpected-failure"},
		{"wrong exit", result{text: trace}, "Busy", "unexpected-failure"},
		{"missing trace", result{text: violation, code: 12}, "Busy", "unexpected-failure"},
		{"syntax", result{text: "Parsing or semantic analysis failed", code: 1}, "", "compile-error"},
		{"timeout", result{text: trace, status: "timeout"}, "Busy", "timeout"},
		{"counterexample", result{text: trace, code: 12}, "Busy", "caught"},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			status, detail := classifyTLC(scenario.out, scenario.expected)
			assert.Equal(test, scenario.want, status)
			if status == "caught" {
				assert.Equal(test, "Busy (2 steps) Reserve -> Stop", detail)
			}
		})
	}
}

func TestLeanAudit(test *testing.T) {
	spec := manifest{Module: "Lease", Lean: []string{"safe", "witnesses"}}
	const reports = "'Lease.safe' depends on axioms: [propext]\n'Lease.witnesses' does not depend on any axioms\n"
	const marker = "Axiom audit passed\n"
	assert.Equal(test, "pass", spec.classifyLean(result{status: "pass", text: reports + marker}).status)
	for _, text := range []string{"", reports, marker, reports + marker + marker, reports + reports + marker, strings.Replace(reports, "safe", "other", 1) + marker} {
		assert.Equal(test, "incomplete", spec.classifyLean(result{status: "pass", text: text}).status)
	}
}

func TestGoVerdicts(test *testing.T) {
	spec := manifest{Packages: []string{"pkg"}, Replay: "^TestReplay", Tests: []string{"TestReplay"}}
	change := mutation{ID: "M1", Replay: signature{Test: "TestReplay", Pattern: "released twice"}}
	const start = `{"Action":"run","Test":"TestReplay","Package":"pkg"}` + "\n"
	const pass = start + `{"Action":"pass","Test":"TestReplay","Package":"pkg"}
{"Action":"pass","Package":"pkg"}`
	const fail = start + `{"Action":"output","Test":"TestReplay","Package":"pkg","Output":"released twice"}
{"Action":"fail","Test":"TestReplay","Package":"pkg"}
{"Action":"fail","Package":"pkg"}`
	status, baseline := spec.classifyGo(result{text: pass}, "replay", mutation{}, nil)
	require.Equal(test, "pass", status)
	status, _ = spec.classifyGo(result{text: pass}, "existing", mutation{}, nil)
	assert.Equal(test, "unexpected-replay", status)
	status, _ = spec.classifyGo(result{text: fail, code: 1}, "replay", mutation{}, nil)
	assert.Equal(test, "baseline-failure", status)
	status, _ = spec.classifyGo(result{text: pass}, "restored", mutation{}, testSet{"pkg/TestOriginal": true})
	assert.Equal(test, "not-covered", status)
	for _, scenario := range []struct {
		name string
		out  result
		want string
	}{
		{"miss", result{text: pass}, "missed"},
		{"match", result{text: fail, code: 1}, "caught"},
		{"wrong output", result{text: strings.Replace(fail, "twice", "once", 1), code: 1}, "unexpected-failure"},
		{"other test", result{text: strings.ReplaceAll(fail, "TestReplay", "Other"), code: 1}, "not-covered"},
		{"skip", result{text: `{"Action":"skip"}`}, "not-covered"},
		{"no tests", result{}, "not-covered"},
		{"no completion", result{text: start}, "not-covered"},
		{"duplicate", result{text: start + pass}, "invalid-result"},
		{"wrong package", result{text: strings.ReplaceAll(pass, "pkg", "other")}, "not-covered"},
		{"build", result{text: `{"Action":"build-fail"}`, code: 1}, "compile-error"},
		{"timeout", result{text: "panic: test timed out", code: 1}, "timeout"},
		{"race", result{text: "DATA RACE", code: 1}, "tool-error"},
		{"malformed", result{text: "bad JSON"}, "tool-error"},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			got, _ := spec.classifyGo(scenario.out, "replay", change, baseline)
			assert.Equal(test, scenario.want, got)
		})
	}
}
