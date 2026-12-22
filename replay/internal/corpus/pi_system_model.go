package corpus

import (
	"bytes"
	"path"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/protocol/rawjson"
)

// Pi 1.10 automatically emits a model section when the next request's route
// changes. Count only the full section for the exact route selected in the plan.
func piPlannedModelSection(plan, models tool.Object) map[string]string {
	provider, model, _ := strings.Cut(tool.Str(plan["model"]), "/")
	if plan["provider"] != "pi" || plan["caseId"] != "SDK-CASE-044" ||
		plan["driverProfile"] != "ordinary-resume" || plan["piAdmission"] != true ||
		plan["cliVersion"] != PiVersion || provider == "" || model == "" ||
		strings.ContainsAny(provider+model, " \t\r\n<>()") {
		return nil
	}
	route := tool.Obj(tool.Obj(models["providers"])[provider])
	if tool.Str(route["apiKey"]) != provider {
		return nil
	}
	var name string
	for _, item := range tool.Array(route["models"]) {
		if tool.Obj(item)["id"] == model {
			if name != "" {
				return nil
			}
			name = tool.Str(tool.Obj(item)["name"])
			if name == "" || strings.TrimSpace(name) != name || strings.ContainsAny(name, "\t\r\n<>()") {
				return nil
			}
		}
	}
	if name == "" {
		return nil
	}
	details := "provider: " + provider
	if name != model {
		details = "id: " + model + ", " + details
	}
	return map[string]string{
		provider: "<model>\nYou are powered by the model " + name + " (" + details + ").\n</model>",
	}
}

func piPlannedModelSections(name string, data []byte, alias, expected string) (int, bool) {
	if expected == "" {
		return 0, true
	}
	history := path.Dir(name) == "history/runtime/config/sessions/admission" && path.Ext(name) == ".jsonl"
	protocol := name == "raw/raw.jsonl" || name == "remote-probe/raw/raw.jsonl"
	if !history && !protocol {
		return 0, true
	}
	total := 0
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		if !bytes.Contains(line, []byte(alias)) && !bytes.Contains(line, []byte(`\u`)) && !bytes.Contains(line, []byte(`\/`)) {
			continue
		}
		value, err := rawjson.Parse(line)
		if err != nil {
			return 0, false
		}
		// An escaped occurrence must not be hidden by the byte-oriented scan.
		if piDecodedAliasCount(value, alias) > bytes.Count(line, []byte(alias)) {
			return 0, false
		}
		if history && piJSONText(piJSONField(value, "type")) == "message" {
			total += piSystemModelCount(piJSONField(value, "message"), expected, alias)
		}
		if protocol && piJSONText(piJSONField(value, "direction")) == "s2c" {
			wire := piJSONField(value, "wire")
			switch piJSONText(piJSONField(wire, "type")) {
			case "message_start", "message_end":
				total += piSystemModelCount(piJSONField(wire, "message"), expected, alias)
			case "agent_end":
				for _, message := range piJSONField(wire, "messages").Elements() {
					total += piSystemModelCount(message, expected, alias)
				}
			}
		}
	}
	return total, true
}

func piSystemModelCount(message rawjson.Value, expected, alias string) int {
	model := piJSONField(piJSONField(message, "sections"), "model")
	if piJSONText(piJSONField(message, "role")) == "system" &&
		piJSONText(piJSONField(message, "content")) == "" && piJSONField(message, "content").Kind() == rawjson.String &&
		piJSONText(model) == expected && bytes.Count(model.Raw(), []byte(alias)) == 1 {
		return 1
	}
	return 0
}

func piDecodedAliasCount(value rawjson.Value, alias string) int {
	count := strings.Count(piJSONText(value), alias)
	for _, key := range value.Keys() {
		count += strings.Count(key, alias) + piDecodedAliasCount(piJSONField(value, key), alias)
	}
	for _, item := range value.Elements() {
		count += piDecodedAliasCount(item, alias)
	}
	return count
}

func piJSONField(value rawjson.Value, key string) rawjson.Value {
	field, _ := value.Member(key)
	return field
}

func piJSONText(value rawjson.Value) string {
	text, _ := value.String()
	return text
}
