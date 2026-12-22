package corpus

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

func TestAdoptionCopyCarriesSealedOfficialLoginReceipt(t *testing.T) {
	plan := tool.Object{
		"provider": "antigravity", "caseId": "SDK-CASE-044", "driverProfile": "ordinary-resume",
		"model": "gemini-helium", "authMode": AntigravityAuthOfficialLogin,
		"cliSHA256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	source := filepath.Join(t.TempDir(), "source")
	materialRoot := filepath.Join(source, "material")
	require.NoError(t, os.MkdirAll(materialRoot, 0o700))
	receipt := tool.Object{
		"schemaVersion": 1, "authMode": AntigravityAuthOfficialLogin, "model": "gemini-helium",
		"nativeSHA256": plan["cliSHA256"], "initialStatus": 0, "loginInvoked": false, "confirmedStatus": 0,
	}
	require.NoError(t, tool.WriteJSON(filepath.Join(materialRoot, AntigravityAuthenticationFile), receipt))
	receiptHash, err := tool.FileDigest(filepath.Join(materialRoot, AntigravityAuthenticationFile))
	require.NoError(t, err)
	manifest := tool.Object{"files": tool.Object{AntigravityAuthenticationFile: receiptHash}}
	require.NoError(t, tool.WriteJSON(filepath.Join(materialRoot, "manifest.json"), manifest))
	manifestHash, err := tool.FileDigest(filepath.Join(materialRoot, "manifest.json"))
	require.NoError(t, err)
	material := Material{
		FormatVersion: 2, ID: "material", Kind: "capture", Action: "record", Provenance: "official",
		ManifestSHA256: manifestHash, Files: map[string]string{
			AntigravityAuthenticationFile: receiptHash,
			"manifest.json":               manifestHash,
		},
	}
	require.NoError(t, tool.WriteJSON(filepath.Join(materialRoot, "material.json"), material))
	materialHash, err := tool.FileDigest(filepath.Join(materialRoot, "material.json"))
	require.NoError(t, err)
	selection := PackageSelection{
		SchemaVersion: 2, MaterialID: material.ID,
		Material: PackageSelectionReference{Path: "material/material.json", SHA256: materialHash},
	}
	target := filepath.Join(t.TempDir(), "adopted")
	require.NoError(t, copySelectedPackage(source, target, selection))
	adoptedRoot := filepath.Join(target, "material")
	require.FileExists(t, filepath.Join(adoptedRoot, AntigravityAuthenticationFile))
	require.NoFileExists(t, filepath.Join(target, AntigravityAuthenticationFile))
	require.NoError(t, CheckMaterialInventory(adoptedRoot, material))
	require.NoError(t, ValidateAntigravityAuthentication(adoptedRoot, plan))
	require.NoError(t, os.WriteFile(filepath.Join(adoptedRoot, AntigravityAuthenticationFile), []byte("{}\n"), 0o600))
	require.ErrorContains(t, CheckMaterialInventory(adoptedRoot, material), "hash mismatch")
}

func TestFinalPackageReadsSealedOfficialLoginReceiptFromMaterialRoot(t *testing.T) {
	root := t.TempDir()
	materialRoot := filepath.Join(root, "material")
	executionRoot := filepath.Join(root, "executions", "execution")
	overlay := filepath.Join(t.TempDir(), "executions", "execution")
	require.NoError(t, os.MkdirAll(materialRoot, 0o700))
	require.NoError(t, os.MkdirAll(executionRoot, 0o700))
	plan := tool.Object{
		"provider": "antigravity", "caseId": "SDK-CASE-044", "driverProfile": "ordinary-resume",
		"model": "gemini-helium", "modelBackend": "google", "authMode": AntigravityAuthOfficialLogin,
		"sourcePlanSHA256": "source-plan", "cliSHA256": "cli-digest", "args": []any{"acp"},
	}
	require.NoError(t, tool.WriteJSON(filepath.Join(materialRoot, "plan.json"), plan))
	receipt := tool.Object{
		"schemaVersion": 1, "authMode": AntigravityAuthOfficialLogin, "model": "gemini-helium",
		"nativeSHA256": "cli-digest", "initialStatus": 0, "loginInvoked": false, "confirmedStatus": 0,
	}
	require.NoError(t, tool.WriteJSON(filepath.Join(materialRoot, AntigravityAuthenticationFile), receipt))
	prepared := tool.Object{
		"schemaVersion": 3, "fixtureId": "fixture", "executionId": "execution", "sourcePlanSHA256": "source-plan",
		"authMode": AntigravityAuthOfficialLogin, "cliSHA256": "cli-digest", "args": []any{"acp"},
		"modelBackend": "google", "root": overlay, "home": filepath.Join(overlay, "home"),
		"config": filepath.Join(overlay, "config"), "tmp": filepath.Join(overlay, "tmp"),
	}
	preparedPath := filepath.Join(executionRoot, "prepared-plan.json")
	require.NoError(t, tool.WriteJSON(preparedPath, prepared))
	executionPath := filepath.Join(executionRoot, "execution.json")
	require.NoError(t, tool.WriteJSON(executionPath, tool.Object{"executionId": "execution"}))
	preparedHash, err := tool.FileDigest(preparedPath)
	require.NoError(t, err)
	executionHash, err := tool.FileDigest(executionPath)
	require.NoError(t, err)
	isolation := tool.Object{
		"schemaVersion": 3, "method": "native-preparation", "policy": "personal-skills-v1",
		"fixtureId": "fixture", "executionId": "execution", "materialId": "material",
		"sourcePlanSHA256": "source-plan", "planSHA256": "plan", "manifestSHA256": "manifest",
		"authMode": AntigravityAuthOfficialLogin, "native": tool.Object{"sha256": "cli-digest", "args": []any{"acp"}},
		"execution":    tool.Object{"path": "executions/execution/execution.json", "sha256": executionHash},
		"preparedPlan": tool.Object{"path": "executions/execution/prepared-plan.json", "sha256": preparedHash},
		"cwd":          filepath.Join(overlay, "workspace"),
		"environment": tool.Object{
			"HOME": filepath.Join(overlay, "home"), "TMPDIR": filepath.Join(overlay, "tmp"),
			"XDG_CONFIG_HOME":                 filepath.Join(overlay, "home", ".config"),
			"XDG_CACHE_HOME":                  filepath.Join(overlay, "home", ".cache"),
			"XDG_DATA_HOME":                   filepath.Join(overlay, "home", ".local", "share"),
			"AGENT_REPLAY_ANTIGRAVITY_CONFIG": filepath.Join(overlay, "config"),
		},
	}
	require.NoError(t, tool.WriteJSON(filepath.Join(executionRoot, "isolation.json"), isolation))
	material := Material{
		ID: "material", FormatVersion: 3, PlanSHA256: "plan", SourcePlanSHA256: "source-plan", ManifestSHA256: "manifest",
		OfficialOrigin: &OfficialOrigin{FixtureID: "fixture"},
	}
	require.NoError(t, validatePackagePreparation(root, "execution", material))
	require.NoError(t, os.Rename(filepath.Join(materialRoot, AntigravityAuthenticationFile), filepath.Join(root, AntigravityAuthenticationFile)))
	require.ErrorContains(t, validatePackagePreparation(root, "execution", material), "receipt is missing")
}
