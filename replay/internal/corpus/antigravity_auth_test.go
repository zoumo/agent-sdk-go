package corpus

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

func antigravityAuthPlan() tool.Object {
	return tool.Object{
		"provider":      "antigravity",
		"caseId":        "SDK-CASE-044",
		"driverProfile": "ordinary-resume",
		"model":         "gemini-helium",
		"authMode":      AntigravityAuthOfficialLogin,
		"cliSHA256":     "fixture-native-digest",
	}
}

func TestValidateAntigravityAuthModeUsesTheFrozenShape(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		mutate func(tool.Object)
		valid  bool
	}{
		{"official login", func(tool.Object) {}, true},
		{"legacy absence", func(plan tool.Object) { delete(plan, "authMode") }, true},
		{"unknown mode", func(plan tool.Object) { plan["authMode"] = "fixture" }, false},
		{"non-string", func(plan tool.Object) { plan["authMode"] = true }, false},
		{"other provider", func(plan tool.Object) { plan["provider"] = "pi" }, false},
		{"other case", func(plan tool.Object) { plan["caseId"] = "SDK-CASE-012" }, false},
		{"other profile", func(plan tool.Object) { plan["driverProfile"] = "history" }, false},
		{"other model", func(plan tool.Object) { plan["model"] = "gemini-pro" }, false},
		{"nested object", func(plan tool.Object) {
			plan["scenario"] = tool.Object{"authMode": AntigravityAuthOfficialLogin}
		}, false},
		{"nested array", func(plan tool.Object) {
			plan["steps"] = []any{tool.Object{"authMode": AntigravityAuthOfficialLogin}}
		}, false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			plan := antigravityAuthPlan()
			testCase.mutate(plan)
			if testCase.valid {
				require.NoError(t, ValidateAntigravityAuthMode(plan))
			} else {
				require.Error(t, ValidateAntigravityAuthMode(plan))
			}
		})
	}
}

func TestValidateAntigravityAuthenticationRequiresSettledOfficialProcess(t *testing.T) {
	valid := func() tool.Object {
		return tool.Object{
			"schemaVersion":   1,
			"authMode":        AntigravityAuthOfficialLogin,
			"model":           "gemini-helium",
			"nativeSHA256":    "fixture-native-digest",
			"initialStatus":   1,
			"loginInvoked":    true,
			"confirmedStatus": 0,
			"loginProcess": tool.Object{
				"started": true, "reaped": true, "cleanupComplete": true,
				"exitCode": 0, "args": []any{"acp", "--login", "--disable-telemetry"},
			},
		}
	}
	for _, testCase := range []struct {
		name   string
		mutate func(tool.Object)
		valid  bool
	}{
		{"interactive login", func(tool.Object) {}, true},
		{"existing official login", func(receipt tool.Object) {
			receipt["initialStatus"] = 0
			receipt["loginInvoked"] = false
			delete(receipt, "loginProcess")
		}, true},
		{"wrong native", func(receipt tool.Object) { receipt["nativeSHA256"] = "other" }, false},
		{"extra secret", func(receipt tool.Object) { receipt["credential"] = "fixture" }, false},
		{"inconsistent transition", func(receipt tool.Object) { receipt["loginInvoked"] = false }, false},
		{"unsupported initial status", func(receipt tool.Object) { receipt["initialStatus"] = 2 }, false},
		{"missing process", func(receipt tool.Object) { delete(receipt, "loginProcess") }, false},
		{"unreaped process", func(receipt tool.Object) { tool.Obj(receipt["loginProcess"])["reaped"] = false }, false},
		{"nonzero process", func(receipt tool.Object) { tool.Obj(receipt["loginProcess"])["exitCode"] = 2 }, false},
		{"other arguments", func(receipt tool.Object) { tool.Obj(receipt["loginProcess"])["args"] = []any{"login"} }, false},
		{"unused process", func(receipt tool.Object) {
			receipt["initialStatus"] = 0
			receipt["loginInvoked"] = false
		}, false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			plan := antigravityAuthPlan()
			receipt := valid()
			testCase.mutate(receipt)
			require.NoError(t, tool.WriteJSON(filepath.Join(root, AntigravityAuthenticationFile), receipt))
			err := ValidateAntigravityAuthentication(root, plan)
			if testCase.valid {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}

	root := t.TempDir()
	require.Error(t, ValidateAntigravityAuthentication(root, antigravityAuthPlan()))
	require.NoError(t, ValidateAntigravityAuthentication(root, tool.Object{"provider": "codex"}))
	_, err := os.Stat(filepath.Join(root, AntigravityAuthenticationFile))
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestValidateAntigravityAuthBindingRequiresExactPreparedCopies(t *testing.T) {
	plan := antigravityAuthPlan()
	prepared := tool.Object{"authMode": AntigravityAuthOfficialLogin}
	isolation := tool.Object{"authMode": AntigravityAuthOfficialLogin}
	require.NoError(t, ValidateAntigravityAuthBinding(plan, prepared, isolation))
	require.NoError(t, ValidateAntigravityAuthBinding(tool.Object{"provider": "codex"}, tool.Object{}, tool.Object{}))
	require.Error(t, ValidateAntigravityAuthBinding(tool.Object{"provider": "codex"}, tool.Object{"authMode": nil}))
	delete(prepared, "authMode")
	require.Error(t, ValidateAntigravityAuthBinding(plan, prepared, isolation))
	prepared["authMode"] = AntigravityAuthOfficialLogin
	isolation["authMode"] = "fixture"
	require.Error(t, ValidateAntigravityAuthBinding(plan, prepared, isolation))
}
