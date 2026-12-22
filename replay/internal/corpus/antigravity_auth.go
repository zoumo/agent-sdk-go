package corpus

import (
	"errors"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
)

const (
	AntigravityAuthenticationFile = "authentication.json"
	AntigravityAuthOfficialLogin  = "official-login"
)

var antigravityLoginArgs = []string{"acp", "--login", "--disable-telemetry"}

// ValidateAntigravityAuthMode accepts only the explicitly reviewed official
// login capture. Its absence keeps the historical API-key sequence unchanged.
func ValidateAntigravityAuthMode(plan tool.Object) error {
	if err := rejectNestedAntigravityAuthMode(plan, ""); err != nil {
		return err
	}
	raw, present := plan["authMode"]
	if !present {
		return nil
	}
	mode, ok := raw.(string)
	if !ok || mode != AntigravityAuthOfficialLogin {
		return errors.New("unsupported authentication mode")
	}
	if plan["provider"] != "antigravity" || plan["caseId"] != "SDK-CASE-044" || plan["driverProfile"] != "ordinary-resume" || plan["model"] != "gemini-helium" {
		return errors.New("official-login authentication belongs only to Antigravity SDK-CASE-044 with gemini-helium")
	}
	return nil
}

func rejectNestedAntigravityAuthMode(value any, location string) error {
	switch item := value.(type) {
	case map[string]any:
		for name, child := range item {
			path := name
			if location != "" {
				path = location + "." + name
			}
			if name == "authMode" && location != "" {
				return errors.New("authentication mode is only valid at the plan top level")
			}
			if err := rejectNestedAntigravityAuthMode(child, path); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range item {
			if err := rejectNestedAntigravityAuthMode(child, location+"[]"); err != nil {
				return err
			}
		}
	}
	return nil
}

func AntigravityOfficialLogin(plan tool.Object) bool {
	mode, ok := plan["authMode"].(string)
	return ok && mode == AntigravityAuthOfficialLogin
}

func AntigravityLoginArgs() []string {
	return slices.Clone(antigravityLoginArgs)
}

// ValidateAntigravityAuthBinding requires every prepared form to preserve the
// exact optional plan field. Missing values remain the legacy API-key mode.
func ValidateAntigravityAuthBinding(plan tool.Object, records ...tool.Object) error {
	if err := ValidateAntigravityAuthMode(plan); err != nil {
		return err
	}
	planMode, planPresent := plan["authMode"]
	for _, record := range records {
		recordMode, recordPresent := record["authMode"]
		if recordPresent != planPresent || (recordPresent && !reflect.DeepEqual(recordMode, planMode)) {
			return errors.New("authentication mode differs from its sealed plan")
		}
	}
	return nil
}

// ValidateAntigravityAuthentication seals the non-secret outcome of the
// official CLI's own login status checks. The CLI owns all credential storage.
func ValidateAntigravityAuthentication(root string, plan tool.Object) error {
	if err := ValidateAntigravityAuthMode(plan); err != nil {
		return err
	}
	if !AntigravityOfficialLogin(plan) {
		return nil
	}
	var receipt tool.Object
	if err := tool.ReadJSON(filepath.Join(root, AntigravityAuthenticationFile), &receipt); err != nil {
		return errors.New("official-login authentication receipt is missing")
	}
	allowed := map[string]bool{
		"schemaVersion": true, "authMode": true, "model": true, "nativeSHA256": true,
		"initialStatus": true, "loginInvoked": true, "confirmedStatus": true, "loginProcess": true,
	}
	for name := range receipt {
		if !allowed[name] {
			return errors.New("official-login authentication receipt contains an unsupported field")
		}
	}
	if receipt["schemaVersion"] != float64(1) || receipt["authMode"] != AntigravityAuthOfficialLogin || receipt["model"] != "gemini-helium" || receipt["nativeSHA256"] != plan["cliSHA256"] || receipt["confirmedStatus"] != float64(0) {
		return errors.New("official-login authentication receipt differs from its sealed plan")
	}
	initial, initialOK := receipt["initialStatus"].(float64)
	invoked, invokedOK := receipt["loginInvoked"].(bool)
	if !initialOK || (initial != 0 && initial != 1) || !invokedOK || invoked != (initial == 1) {
		return errors.New("official-login authentication status transition differs")
	}
	if !invoked {
		if _, present := receipt["loginProcess"]; present {
			return errors.New("unused official-login process is present")
		}
		return nil
	}
	process, ok := receipt["loginProcess"].(map[string]any)
	if !ok || len(process) != 5 || process["started"] != true || process["reaped"] != true || process["cleanupComplete"] != true || process["exitCode"] != float64(0) || !slices.Equal(tool.Strings(process["args"]), antigravityLoginArgs) {
		return errors.New("official-login interactive process did not settle")
	}
	return nil
}
