package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/testsupport/replaytest/conformance"
)

func TestLegacyMaterialFormatsPreserveBytesAcrossImportMockExport(t *testing.T) {
	for _, tc := range []struct {
		name          string
		format        string
		formatVersion int
	}{
		{name: "descriptorless legacy", format: "none"},
		{name: "legacy descriptor with stored path", format: "legacy", formatVersion: 0},
		{name: "format two without location", format: "current", formatVersion: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			_, _, env := conformance.IsolatedCommands(t, root, "codex")
			source, sourceHashes, sourceContents := writeLegacyMaterial(t, root, tc.format)
			descriptorless := tc.format == "none"

			fixtureDir := conformance.PrepareFixture(t, env, "--recording", source)
			require.Equal(t, sourceContents, legacyMaterialContents(t, source), "prepare changed its source")
			var index conformance.Object
			require.NoError(t, conformance.ReadJSONFile(filepath.Join(fixtureDir, "packages", "index.json"), &index))
			material := conformance.Obj(conformance.Array(index["materials"])[0])
			materialRoot := conformance.FixtureMaterialRoot(t, fixtureDir, material)
			require.Equal(t, sourceHashes, packageHashes(t, materialRoot))
			if descriptorless {
				require.Equal(t, []string{conformance.Str(material["id"])}, conformance.StringsOf(index["descriptorless"]))
				require.NotContains(t, material, "formatVersion")
				require.NoFileExists(t, filepath.Join(materialRoot, "material.json"))
			} else {
				require.Empty(t, conformance.StringsOf(index["descriptorless"]))
				if tc.formatVersion == 0 {
					require.NotContains(t, material, "formatVersion")
				} else {
					require.EqualValues(t, tc.formatVersion, material["formatVersion"])
				}
				require.NotContains(t, material, "path")
				require.Equal(t, sourceContents["material.json"], conformance.ReadFile(t, filepath.Join(materialRoot, "material.json")))
			}

			require.NoError(t, os.RemoveAll(source))
			require.NoError(t, os.RemoveAll(filepath.Join(root, "stale-location")))
			mock := conformance.RunPreparedMock(t, env, fixtureDir, "", "")
			require.JSONEq(t, "{}\n", mock.Stdout)

			exported := filepath.Join(root, "exported")
			conformance.MustRun(t, env, t.TempDir(), "", "export", "--fixture-dir", fixtureDir, "--output", exported)
			require.Equal(t, sourceContents, legacyMaterialContents(t, exported))
			require.Equal(t, sourceHashes, packageHashes(t, exported))

			require.NoError(t, os.RemoveAll(fixtureDir))
			reimported := conformance.PrepareFixture(t, env, "--recording", exported)
			var reimportedIndex conformance.Object
			require.NoError(t, conformance.ReadJSONFile(filepath.Join(reimported, "packages", "index.json"), &reimportedIndex))
			reimportedMaterial := conformance.Obj(conformance.Array(reimportedIndex["materials"])[0])
			require.Equal(t, sourceHashes, packageHashes(t, conformance.FixtureMaterialRoot(t, reimported, reimportedMaterial)))
			if descriptorless {
				require.Equal(t, []string{conformance.Str(reimportedMaterial["id"])}, conformance.StringsOf(reimportedIndex["descriptorless"]))
			}
			require.JSONEq(t, "{}\n", conformance.RunPreparedMock(t, env, reimported, "", "").Stdout)

			secondExport := filepath.Join(root, "second-export")
			conformance.MustRun(t, env, t.TempDir(), "", "export", "--fixture-dir", reimported, "--output", secondExport)
			require.Equal(t, sourceContents, legacyMaterialContents(t, secondExport))
		})
	}
}

func writeLegacyMaterial(t *testing.T, root, format string) (string, conformance.Object, map[string][]byte) {
	t.Helper()
	source := filepath.Join(root, "legacy-material")
	require.NoError(t, os.MkdirAll(filepath.Join(source, "raw"), 0o700))
	plan := conformance.Object{
		"version": 1, "agentType": "codex", "caseId": "legacy-cli-" + format,
		"driverProfile": "consumer", "project": filepath.Join(root, "recorded-project"),
		"model": "synthetic-model", "cliVersion": "synthetic-conformance-native",
		"scenario": conformance.Object{"files": conformance.Object{"fixture.txt": "fixture\n"}},
	}
	conformance.WriteJSON(t, filepath.Join(source, "plan.json"), plan)
	raw := `{"ordinal":1,"direction":"s2c","epoch":1,"channel":"protocol","wire":{}}` + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(source, "raw", "raw.jsonl"), []byte(raw), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(source, "evidence"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(source, "evidence", "legacy.txt"), []byte("legacy evidence bytes\n"), 0o600))
	conformance.WriteJSON(t, filepath.Join(source, "manifest.json"), conformance.Object{
		"provenance": "consumer", "planSHA256": conformance.DigestFile(t, filepath.Join(source, "plan.json")),
		"files": conformance.Object{"raw.jsonl": conformance.DigestBytes([]byte(raw))},
	})
	hashes := packageHashes(t, source)
	if format != "none" {
		material := conformance.Object{
			"id": "legacy-cli-material", "kind": "material", "action": "mock", "provenance": "consumer",
			"planSHA256": hashes["plan.json"], "manifestSHA256": hashes["manifest.json"],
			"recordingSHA256": hashes["raw/raw.jsonl"], "connections": []string{"main"}, "files": hashes,
		}
		if format == "legacy" {
			material["path"] = filepath.Join(root, "stale-location")
		} else {
			material["formatVersion"] = 2
		}
		conformance.WriteJSON(t, filepath.Join(source, "material.json"), material)
	}
	return source, packageHashes(t, source), legacyMaterialContents(t, source)
}

func legacyMaterialContents(t *testing.T, root string) map[string][]byte {
	t.Helper()
	contents := map[string][]byte{}
	require.NoError(t, filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		contents[filepath.ToSlash(name)] = conformance.ReadFile(t, path)
		return nil
	}))
	return contents
}
