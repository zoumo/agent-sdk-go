package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fixture(test *testing.T) []manifest {
	test.Helper()
	test.Chdir("../../..")
	cases, err := discover("")
	require.NoError(test, err)
	root := test.TempDir()
	require.NoError(test, os.CopyFS(filepath.Join(root, "verification"), os.DirFS("verification")))
	for _, spec := range cases {
		for _, file := range spec.ReplayFiles {
			path := filepath.Join(root, file)
			require.NoError(test, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(test, os.WriteFile(path, nil, 0o600))
		}
		for file := range spec.Sources {
			path := filepath.Join(root, file)
			require.NoError(test, os.MkdirAll(filepath.Dir(path), 0o700))
			data, readErr := os.ReadFile(file)
			require.NoError(test, readErr)
			require.NoError(test, os.WriteFile(path, data, 0o600))
		}
	}
	test.Chdir(root)
	return cases
}

func TestRequiredCases(test *testing.T) {
	cases := fixture(test)
	var ids []string
	for _, spec := range cases {
		ids = append(ids, spec.ID)
		test.Run(spec.ID, func(test *testing.T) {
			dir := filepath.Join("verification", spec.ID)
			path := filepath.Join(dir, "manifest.toml")
			original, err := os.ReadFile(path)
			require.NoError(test, err)
			test.Cleanup(func() { require.NoError(test, os.WriteFile(path, original, 0o600)) })
			test.Run("missing directory", func(test *testing.T) {
				require.NoError(test, os.Rename(dir, "removed"))
				test.Cleanup(func() { require.NoError(test, os.Rename("removed", dir)) })
				for _, selected := range []string{"", spec.ID} {
					_, err := discover(selected)
					assert.ErrorContains(test, err, "missing required case "+spec.ID)
				}
			})
			require.NoError(test, os.Remove(path))
			_, err = discover("")
			assert.ErrorContains(test, err, path)
			reject := func(name, want string, modify func(*manifest)) {
				test.Run(name, func(test *testing.T) {
					broken := spec
					modify(&broken)
					data, err := toml.Marshal(broken)
					require.NoError(test, err)
					require.NoError(test, os.WriteFile(path, data, 0o600))
					_, err = discover("")
					assert.ErrorContains(test, err, path)
					assert.ErrorContains(test, err, want)
				})
			}
			reject("sources", "source hashes", func(spec *manifest) { spec.Sources = nil })
			reject("TLC", "model module", func(spec *manifest) { spec.Module = "" })
			reject("Go", "tests", func(spec *manifest) { spec.Tests = nil })
			reject("duplicate ID", "directory ID", func(broken *manifest) {
				broken.ID = cases[0].ID
				if spec.ID == broken.ID {
					broken.ID = cases[1].ID
				}
			})
			if len(spec.Lean) > 0 {
				reject("Lean", "Lean targets", func(spec *manifest) { spec.Lean = nil })
				for index, target := range spec.Lean {
					reject("missing "+target, target, func(spec *manifest) {
						spec.Lean = slices.Delete(slices.Clone(spec.Lean), index, index+1)
					})
				}
			}
		})
	}
	assert.ElementsMatch(test, []string{"corelease", "interactionledger", "input", "interrupt", "eventstream", "opencode", "background", "sessionrecovery"}, ids)
	require.NoError(test, os.Mkdir("verification/unknown", 0o700))
	_, err := discover("")
	assert.ErrorContains(test, err, "unregistered case")
	selected, err := discover("input")
	require.NoError(test, err)
	require.Len(test, selected, 1)
	assert.Equal(test, "input", selected[0].ID)
}

func TestFormalResults(test *testing.T) {
	cases := fixture(test)
	test.Setenv("TLA2TOOLS", "stub.jar")
	test.Setenv("LEAN_SYSROOT", test.TempDir())
	require.NoError(test, os.WriteFile("stub.jar", nil, 0o600))
	require.NoError(test, os.WriteFile("verification/tla2tools.sha256", fmt.Appendf(nil, "%x", sha256.Sum256(nil)), 0o600))
	pin, err := os.ReadFile("verification/lean-toolchain")
	require.NoError(test, err)
	version := strings.TrimPrefix(strings.TrimSpace(string(pin)), "leanprover/lean4:v")
	for _, scenario := range []struct{ name, selected, fault, want string }{
		{"all", "", "", ""},
		{"selected", "eventstream", "", ""},
		{"empty TLC", "input", "java", "M0-tlc tool-error"},
		{"empty audit", "interrupt", "lean", "proof audit incomplete"},
		{"missing combined witness", "corelease", "witnesses", "proof audit incomplete"},
		{"missing answer witness", "interactionledger", "witnessA5", "proof audit incomplete"},
		{"missing interrupt witness", "interrupt", "witnessT5", "proof audit incomplete"},
		{"empty Go", "interactionledger", "go", "M0-replay not-covered"},
		{"no tests", "input", "no-tests", "M0-replay not-covered"},
		{"skipped", "corelease", "skip", "M0-replay not-covered"},
		{"timeout", "input", "timeout", "M0-replay timeout"},
		{"failed tool", "eventstream", "error", "M0-replay tool-error"},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			selected, err := discover(scenario.selected)
			require.NoError(test, err)
			var report strings.Builder
			invoke := func(dir string, _ time.Duration, args ...string) result {
				tool := filepath.Base(args[0])
				last := args[len(args)-1]
				switch tool {
				case "java":
					require.True(test, filepath.IsAbs(dir))
					require.Contains(test, args, "-Djava.io.tmpdir="+dir)
					if scenario.fault == tool {
						return result{status: "pass"}
					}
					data, err := os.ReadFile(filepath.Join(dir, last+".cfg"))
					require.NoError(test, err)
					lines := strings.Split(strings.TrimSpace(string(data)), "\n")
					require.Contains(test, lines[0], "Mutation = 0 ")
					if len(lines) == 2 {
						target := strings.TrimPrefix(lines[1], "INVARIANT ")
						return result{code: 12, text: "Error: Invariant " + target + " is violated.\nState 2: <Step line 4>"}
					}
					return result{text: "Model checking completed. No error has been found.\n1 distinct states found, 0 states left on queue."}
				case "lean":
					if last == "--version" {
						return result{status: "pass", text: "Lean (version " + version + ", test)\n"}
					}
					if last != "Audit.lean" || scenario.fault == tool {
						return result{status: "pass"}
					}
					var text strings.Builder
					for _, spec := range selected {
						if spec.ID == filepath.Base(filepath.Dir(dir)) {
							for _, target := range spec.Lean {
								if target == scenario.fault {
									continue
								}
								fmt.Fprintf(&text, "'%s.%s' does not depend on any axioms\n", spec.Module, target)
							}
						}
					}
					return result{status: "pass", text: text.String() + "Axiom audit passed\n"}
				case "go":
					require.Contains(test, args, "-buildvcs=true")
					require.NotContains(test, args, "-overlay")
					switch scenario.fault {
					case "go":
						return result{status: "pass"}
					case "no-tests":
						return result{text: `{"Action":"pass","Package":"pkg"}`}
					case "skip":
						return result{text: `{"Action":"skip"}`}
					case "timeout":
						return result{status: "timeout"}
					case "error":
						return result{code: 2}
					}
					for _, spec := range selected {
						if slices.Contains(args, spec.Replay) {
							var text strings.Builder
							for index, name := range spec.Tests {
								for _, action := range []string{"run", "pass"} {
									fmt.Fprintf(&text, `{"Action":%q,"Package":%q,"Test":%q}`+"\n", action, spec.Packages[index%len(spec.Packages)], name)
								}
							}
							for _, pkg := range spec.Packages {
								fmt.Fprintf(&text, `{"Action":"pass","Package":%q}`+"\n", pkg)
							}
							return result{text: text.String()}
						}
					}
				}
				test.Fatalf("unexpected command %v", args)
				return result{}
			}
			err = verifyCases(selected, test.TempDir(), &report, "", invoke)
			if scenario.want != "" {
				require.ErrorContains(test, err, scenario.selected+": "+scenario.want)
				return
			}
			require.NoError(test, err)
			for _, spec := range cases {
				if scenario.selected == "" || scenario.selected == spec.ID {
					assert.Contains(test, report.String(), spec.ID+" pass\n")
				} else {
					assert.NotContains(test, report.String(), "["+spec.ID+"]")
				}
			}
		})
	}
}

func TestMissingResults(test *testing.T) {
	for _, missing := range []string{"sources", "M0-tlc", "M0-replay", "lean"} {
		test.Run(missing, func(test *testing.T) {
			check := runner{manifest: manifest{ID: "interrupt"}, results: map[string]string{
				"sources": "pass", "M0-tlc": "pass", "M0-replay": "pass", "lean": "pass",
			}}
			delete(check.results, missing)
			assert.ErrorContains(test, check.complete(""), missing)
		})
	}
}
