package catalog

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay/data"
)

var behaviorTestProviders = []string{"codex", "claude", "pi", "antigravity"}

func TestBehaviorAdmissionRejectsInvalidRequirements(t *testing.T) {
	tests := []struct {
		name string
		edit func(*admissionManifest)
		want string
	}{
		{"duplicate provider", func(m *admissionManifest) {
			m.Requirements[0].Providers = append(m.Requirements[0].Providers, "codex")
		}, "duplicate item codex/"},
		{"unknown provider", func(m *admissionManifest) {
			m.Requirements[0].Providers[0] = "unknown"
		}, "unknown provider"},
		{"unknown case", func(m *admissionManifest) {
			m.Requirements[0].Items[0].Case = "conversation.unknown"
		}, "unknown execution conversation.unknown"},
		{"unknown variant", func(m *admissionManifest) {
			m.Requirements[0].Items[0].Variant = "unknown"
		}, "unknown execution conversation.follow-up[unknown]"},
		{"missing variant", func(m *admissionManifest) {
			for i, item := range m.Requirements[0].Items {
				if item.Variant == "streamable-http" {
					m.Requirements[0].Items[i].Variant = ""
				}
			}
		}, "unknown execution tools.call-external-mcp"},
		{"duplicate variant masks omitted variant", func(m *admissionManifest) {
			for i, item := range m.Requirements[0].Items {
				if item.Variant == "streamable-http" {
					m.Requirements[0].Items[i].Variant = "stdio"
				}
			}
		}, "duplicate item codex/tools.call-external-mcp[stdio]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := behaviorFiles(t)
			var manifest admissionManifest
			require.NoError(t, json.Unmarshal(files[AdmissionFile].Data, &manifest))
			tt.edit(&manifest)
			raw, err := json.Marshal(manifest)
			require.NoError(t, err)
			files[AdmissionFile].Data = raw
			_, err = ReadBehaviors(files, behaviorTestProviders, nil)
			require.ErrorContains(t, err, tt.want)
		})
	}
}

func TestBehaviorCatalogRejectsInvalidReferences(t *testing.T) {
	tests := []struct {
		name string
		edit func(*BehaviorSnapshot)
		want string
	}{
		{"duplicate case", func(s *BehaviorSnapshot) {
			s.Cases = append(s.Cases, s.Cases[0])
		}, "duplicate behavior key"},
		{"duplicate variant", func(s *BehaviorSnapshot) {
			executions := &s.Cases[1].Executions
			*executions = append(*executions, (*executions)[0])
		}, "duplicate execution"},
		{"unknown goal", func(s *BehaviorSnapshot) {
			s.Cases[0].Goal = "unknown"
		}, "no valid goal"},
		{"unknown journey case", func(s *BehaviorSnapshot) {
			s.Journeys[0].Cases[0].Case = "history.unknown"
		}, "references unknown execution history.unknown"},
		{"unknown related case", func(s *BehaviorSnapshot) {
			s.Goals[0].Related[0] = "session.unknown"
		}, "invalid related behavior"},
		{"unknown source", func(s *BehaviorSnapshot) {
			s.Cases[0].Executions[0].MaterialID = "SDK-CASE-999"
		}, "unknown driver material"},
		{"lost source assertion", func(s *BehaviorSnapshot) {
			for i := range s.Cases {
				if s.Cases[i].Key == "config.replace-system-instruction-at-resume" {
					s.Cases[i].Executions[0].DriverChecks = nil
				}
			}
		}, "loses assertion \"resume-instruction\""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := behaviorFiles(t)
			var snapshot BehaviorSnapshot
			require.NoError(t, json.Unmarshal(files["catalog.json"].Data, &snapshot))
			tt.edit(&snapshot)
			raw, err := json.Marshal(snapshot)
			require.NoError(t, err)
			files["catalog.json"].Data = raw
			_, err = ReadBehaviors(files, behaviorTestProviders, nil)
			require.ErrorContains(t, err, tt.want)
		})
	}
}

func TestBehaviorMaterialFollowsCaseIdentityWhenGoalChanges(t *testing.T) {
	files := behaviorFiles(t)
	material := BehaviorMaterial{
		Provider: "codex", MaterialID: "SDK-CASE-001", Path: "codex/SDK-US-001/SDK-CASE-001/attempt",
		DescriptorSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		PlanSHA256:       "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		ManifestSHA256:   "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		RecordingSHA256:  "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
	}
	original, err := ReadBehaviors(files, behaviorTestProviders, []BehaviorMaterial{material})
	require.NoError(t, err)
	edited := original.Cases[0]
	require.Equal(t, "conversation.follow-up", edited.Key)
	edited.Goal = "tools"
	original.Cases[0] = edited
	raw, err := json.Marshal(original)
	require.NoError(t, err)
	files["catalog.json"].Data = raw
	moved, err := ReadBehaviors(files, behaviorTestProviders, []BehaviorMaterial{material})
	require.NoError(t, err)
	assert.Equal(t, "tools", moved.Cases[0].Goal)
	assert.Equal(t, edited.Key, moved.Cases[0].Key)
	assert.Equal(t, edited.Executions[0].Bindings["codex"].BaselineMaterial, moved.Cases[0].Executions[0].Bindings["codex"].BaselineMaterial)
	assert.Equal(t, original.Admission, moved.Admission)
	material.MaterialID = "SDK-CASE-999"
	_, err = ReadBehaviors(files, behaviorTestProviders, []BehaviorMaterial{material})
	require.ErrorContains(t, err, "invalid or duplicate baseline material")
}

func behaviorFiles(t *testing.T) fstest.MapFS {
	t.Helper()
	files := fstest.MapFS{}
	for _, name := range []string{"catalog.json", "drivers.json", "bindings/codex.json", "bindings/claude.json", "bindings/pi.json", "bindings/antigravity.json", AdmissionFile} {
		raw, err := fs.ReadFile(data.Behavior(), name)
		require.NoError(t, err)
		files[name] = &fstest.MapFile{Data: raw}
	}
	// Keep malformed-policy tests independent of the release checklist.
	files[AdmissionFile].Data = []byte(`{
		"schemaVersion":1, "version":"1.0.0", "contractVersion":"1.0.0",
		"requirements":[{"providers":["codex"],"items":[
			{"case":"conversation.follow-up"},
			{"case":"tools.call-external-mcp","variant":"stdio"},
			{"case":"tools.call-external-mcp","variant":"streamable-http"}
		]}]
	}`)
	return files
}

func TestManifestAloneChangesAdmission(t *testing.T) {
	files := behaviorFiles(t)
	before, err := ReadBehaviors(files, behaviorTestProviders, nil)
	require.NoError(t, err)
	var manifest admissionManifest
	require.NoError(t, json.Unmarshal(files[AdmissionFile].Data, &manifest))
	removed := manifest.Requirements[0].Items[0]
	added := BehaviorRef{Case: "conversation.read-attachment", Variant: "pdf"}
	manifest.Requirements[0].Items[0] = added
	files[AdmissionFile].Data, err = json.Marshal(manifest)
	require.NoError(t, err)
	after, err := ReadBehaviors(files, behaviorTestProviders, nil)
	require.NoError(t, err)
	for _, ref := range []BehaviorRef{added, removed} {
		old, err := before.Resolve("codex", ref.Case, ref.Variant)
		require.NoError(t, err)
		current, err := after.Resolve("codex", ref.Case, ref.Variant)
		require.NoError(t, err)
		require.Equal(t, ref == added, current.Admission)
		require.NotEqual(t, old.Admission, current.Admission)
		require.NotEqual(t, old.AdmissionSHA256, current.AdmissionSHA256)
		require.True(t, current.MatchesRecordedBehavior(old.BehaviorIdentity))
	}
}

func TestAdmissionWaiversAreSeparateAndStrict(t *testing.T) {
	files := behaviorWaiverFiles(t)
	snapshot, err := ReadBehaviors(files, behaviorTestProviders, behaviorWaiverMaterials())
	require.NoError(t, err)
	require.Len(t, snapshot.Admission.Waivers, 2)
	assert.Equal(t, AdmissionWaiver{
		Provider:     "antigravity",
		BehaviorRef:  BehaviorRef{Case: "session.execution-failure"},
		Assertion:    "execution-failure",
		AgentVersion: "1.6.1",
		Reason:       "agy ACP 将已启动主轮的上游模型错误作为普通文本返回，最终响应为 end_turn，SDK 未收到结构化错误。",
		Evidence:     "agy 1.6.1 ACP，SDK b463cf9b。主轮 read_file 完成后上游 HTTP 400，原生 end_turn、SDK idle 且 Error=nil，同连接 ListSessions 成功。成功对照可复述相同警告。",
		RevokeWhen:   "升级或变更 ACP 路径时重验。可交付同一主轮的原生明确失败、SDK 错误和结束时移除此条，恢复严格实证验收。",
	}, snapshot.Admission.Waivers[0])
	assert.Equal(t, AdmissionWaiver{
		Provider:     "antigravity",
		BehaviorRef:  BehaviorRef{Case: "session.resume-with-context"},
		Assertion:    "resume-effort",
		AgentVersion: "1.6.1",
		Reason:       "当前正式隔离录制受上游自定义模型路由限制，且隔离环境不继承已有认证，尚无可交付当前 SDK 证明的 resume-effort 原生回执；真实 Helium 已验证原生恢复 effort 路径可用。",
		Evidence:     "agy 1.6.1 旧材料保留并继续执行。agy 1.6.2 在官方登录的真实 Helium 上已验证同 ID session/resume、model 与 medium thought_level 回读及续问。空隔离 HOME/XDG 不继承已有认证，受控自定义模型路由未取得可作为隔离正式录制目标的证明。",
		RevokeWhen:   "当隔离录制能够在不复制或继承既有认证的前提下，证明指定自定义模型路由与可用认证并产出可严格回放、官方验证采用的原生 resume-effort 回执时撤销；升级 agy 或变更认证、路由、恢复协议后先复验。",
	}, snapshot.Admission.Waivers[1])
	resolved, err := snapshot.Resolve("antigravity", "session.execution-failure", "")
	require.NoError(t, err)
	assert.True(t, resolved.Admission)
	assert.Len(t, resolved.Assertions, 1)
	assert.Equal(t, "planned", resolved.Binding.Mode)
	assert.Equal(t, "SDK-CASE-065", resolved.Binding.MaterialID)
	resumed, err := snapshot.Resolve("antigravity", "session.resume-with-context", "")
	require.NoError(t, err)
	assert.True(t, resumed.Admission)
	assert.Len(t, resumed.Assertions, 9)
	assert.Contains(t, resumed.Assertions, "resume-effort")
	assert.Equal(t, "live-selected-path", resumed.Binding.Mode)
	require.NotNil(t, resumed.Binding.BaselineMaterial)

	tests := []struct {
		name string
		edit func(*admissionManifest)
		want string
	}{
		{"empty reason", func(m *admissionManifest) { m.Waivers[0].Reason = "" }, "incomplete or invalid metadata"},
		{"empty evidence", func(m *admissionManifest) { m.Waivers[0].Evidence = " " }, "incomplete or invalid metadata"},
		{"empty revocation", func(m *admissionManifest) { m.Waivers[0].RevokeWhen = "\n" }, "incomplete or invalid metadata"},
		{"invalid agent version", func(m *admissionManifest) { m.Waivers[0].AgentVersion = "1.6" }, "incomplete or invalid metadata"},
		{"duplicate target", func(m *admissionManifest) { m.Waivers = append(m.Waivers, m.Waivers[0]) }, "duplicates assertion"},
		{"unknown provider", func(m *admissionManifest) { m.Waivers[0].Provider = "unknown" }, "has no binding for provider"},
		{"unknown case", func(m *admissionManifest) { m.Waivers[0].Case = "session.unknown" }, "unknown behavior"},
		{"unknown variant", func(m *admissionManifest) { m.Waivers[0].Variant = "unknown" }, "unknown variant"},
		{"wildcard case", func(m *admissionManifest) { m.Waivers[0].Case = "*" }, "unknown behavior"},
		{"unknown assertion", func(m *admissionManifest) { m.Waivers[0].Assertion = "unknown" }, "unknown assertion"},
		{"not required", func(m *admissionManifest) { m.Waivers[0].Case = "decision.deny-command" }, "does not target a Required execution"},
		{"live binding", func(m *admissionManifest) {
			m.Waivers[0].Provider = "codex"
		}, "only applies to a single-assertion planned execution"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := behaviorWaiverFiles(t)
			var manifest admissionManifest
			require.NoError(t, json.Unmarshal(files[AdmissionFile].Data, &manifest))
			tt.edit(&manifest)
			files[AdmissionFile].Data = mustJSON(t, manifest)
			_, err := ReadBehaviors(files, behaviorTestProviders, behaviorWaiverMaterials())
			require.ErrorContains(t, err, tt.want)
		})
	}
	t.Run("unknown waiver field", func(t *testing.T) {
		files := behaviorWaiverFiles(t)
		misspelled := "vari" + "ent"
		files[AdmissionFile].Data = bytes.Replace(files[AdmissionFile].Data, []byte(`"agentVersion":"1.6.1"`), []byte(`"`+misspelled+`":"1.6.1"`), 1)
		_, err := ReadBehaviors(files, behaviorTestProviders, behaviorWaiverMaterials())
		require.ErrorContains(t, err, `has unknown field "`+misspelled+`"`)
	})
}

func TestPartialAdmissionWaiverRequiresQualifiedMaterialWhenIndexed(t *testing.T) {
	_, err := ReadBehaviors(behaviorWaiverFiles(t), behaviorTestProviders, nil)
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		edit func(*BehaviorMaterial)
		want string
	}{
		{"verification", func(material *BehaviorMaterial) { material.Verification = "failed" }, "only applies to a single-assertion planned execution"},
		{"adoption", func(material *BehaviorMaterial) { material.Adoption = "missing" }, "only applies to a single-assertion planned execution"},
		{"path", func(material *BehaviorMaterial) { material.Path = "antigravity/SDK-US-001/SDK-CASE-044/replacement" }, "pinned baseline material does not match"},
		{"descriptor", func(material *BehaviorMaterial) { material.DescriptorSHA256 = strings.Repeat("a", 64) }, "pinned baseline material does not match"},
		{"plan", func(material *BehaviorMaterial) { material.PlanSHA256 = strings.Repeat("b", 64) }, "pinned baseline material does not match"},
		{"manifest", func(material *BehaviorMaterial) { material.ManifestSHA256 = strings.Repeat("c", 64) }, "pinned baseline material does not match"},
		{"recording", func(material *BehaviorMaterial) { material.RecordingSHA256 = strings.Repeat("d", 64) }, "pinned baseline material does not match"},
		{"qualification", func(material *BehaviorMaterial) { material.Qualification.QualifiedAt = "2026-12-20T09:08:42.643648Z" }, "pinned baseline material does not match"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			materials := behaviorWaiverMaterials()
			tc.edit(&materials[0])
			_, err := ReadBehaviors(behaviorWaiverFiles(t), behaviorTestProviders, materials)
			require.ErrorContains(t, err, tc.want)
		})
	}
	t.Run("missing indexed material", func(t *testing.T) {
		_, err := ReadBehaviors(behaviorWaiverFiles(t), behaviorTestProviders, []BehaviorMaterial{})
		require.ErrorContains(t, err, "pinned baseline material does not match the indexed material")
	})
}

func TestAdmissionWaiverMaterialPinsAreStrict(t *testing.T) {
	tests := []struct {
		name string
		edit func(*admissionManifest)
		want string
	}{
		{"missing pin", func(m *admissionManifest) { m.WaiverMaterials = nil }, "requires a pinned baseline material"},
		{"unknown pin", func(m *admissionManifest) { m.WaiverMaterials[0].Assertion = "interrupt" }, "requires a pinned baseline material"},
		{"duplicate pin", func(m *admissionManifest) { m.WaiverMaterials = append(m.WaiverMaterials, m.WaiverMaterials[0]) }, "duplicate pinned material"},
		{"planned pin", func(m *admissionManifest) {
			pin := m.WaiverMaterials[0]
			pin.BehaviorRef = BehaviorRef{Case: "session.execution-failure"}
			pin.Assertion = "execution-failure"
			pin.Material.MaterialID = "SDK-CASE-065"
			pin.Material.Path = "antigravity/SDK-US-065/SDK-CASE-065/attempt"
			m.WaiverMaterials = append(m.WaiverMaterials, pin)
		}, "has a material pin but targets a planned execution"},
		{"wrong material id", func(m *admissionManifest) { m.WaiverMaterials[0].Material.MaterialID = "SDK-CASE-045" }, "invalid pinned baseline material"},
		{"changed pinned recording", func(m *admissionManifest) {
			m.WaiverMaterials[0].Material.RecordingSHA256 = strings.Repeat("e", 64)
		}, "pinned baseline material does not match"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			files := behaviorWaiverFiles(t)
			var manifest admissionManifest
			require.NoError(t, json.Unmarshal(files[AdmissionFile].Data, &manifest))
			tc.edit(&manifest)
			files[AdmissionFile].Data = mustJSON(t, manifest)
			_, err := ReadBehaviors(files, behaviorTestProviders, behaviorWaiverMaterials())
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestAdmissionSchemaCoversCurrentManifest(t *testing.T) {
	schemaRaw, err := fs.ReadFile(data.Behavior(), "admission-v2.schema.json")
	require.NoError(t, err)
	manifestRaw, err := fs.ReadFile(data.Behavior(), AdmissionFile)
	require.NoError(t, err)
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Defs       struct {
			Waiver struct {
				Required             []string                   `json:"required"`
				Properties           map[string]json.RawMessage `json:"properties"`
				AdditionalProperties bool                       `json:"additionalProperties"`
			} `json:"waiver"`
			WaiverMaterial struct {
				Required             []string                   `json:"required"`
				Properties           map[string]json.RawMessage `json:"properties"`
				AdditionalProperties bool                       `json:"additionalProperties"`
			} `json:"waiverMaterial"`
		} `json:"$defs"`
	}
	require.NoError(t, json.Unmarshal(schemaRaw, &schema))
	var manifest map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(manifestRaw, &manifest))
	assert.ElementsMatch(t, slices.Sorted(maps.Keys(manifest)), slices.Sorted(maps.Keys(schema.Properties)))
	assert.False(t, schema.Defs.Waiver.AdditionalProperties)
	assert.ElementsMatch(t, schema.Defs.Waiver.Required, slices.Sorted(maps.Keys(schema.Defs.Waiver.Properties)))
	var waivers []map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(manifest["waivers"], &waivers))
	require.Len(t, waivers, 1)
	for _, waiver := range waivers {
		assert.ElementsMatch(t, slices.Sorted(maps.Keys(waiver)), slices.Sorted(maps.Keys(schema.Defs.Waiver.Properties)))
	}
	assert.False(t, schema.Defs.WaiverMaterial.AdditionalProperties)
	assert.ElementsMatch(t, schema.Defs.WaiverMaterial.Required, slices.Sorted(maps.Keys(schema.Defs.WaiverMaterial.Properties)))
	var pins []map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(manifest["waiverMaterials"], &pins))
	require.Empty(t, pins)
	for _, pin := range pins {
		assert.ElementsMatch(t, slices.Sorted(maps.Keys(pin)), slices.Sorted(maps.Keys(schema.Defs.WaiverMaterial.Properties)))
	}
}

func TestAdmissionWaiverRejectsRequiredRemovalAndCandidateMaterial(t *testing.T) {
	files := behaviorWaiverFiles(t)
	var manifest admissionManifest
	require.NoError(t, json.Unmarshal(files[AdmissionFile].Data, &manifest))
	removed := false
	for i := range manifest.Requirements[0].Items {
		if manifest.Requirements[0].Items[i].Case == "session.execution-failure" {
			manifest.Requirements[0].Items = append(manifest.Requirements[0].Items[:i], manifest.Requirements[0].Items[i+1:]...)
			removed = true
			break
		}
	}
	require.True(t, removed)
	files[AdmissionFile].Data = mustJSON(t, manifest)
	_, err := ReadBehaviors(files, behaviorTestProviders, behaviorWaiverMaterials())
	require.ErrorContains(t, err, "does not target a Required execution")

	files = behaviorWaiverFiles(t)
	material := BehaviorMaterial{
		Provider: "antigravity", MaterialID: "SDK-CASE-065", Path: "antigravity/SDK-US-065/SDK-CASE-065/attempt",
		DescriptorSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		PlanSHA256:       "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		ManifestSHA256:   "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		RecordingSHA256:  "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
	}
	_, err = ReadBehaviors(files, behaviorTestProviders, append(behaviorWaiverMaterials(), material))
	require.ErrorContains(t, err, "only applies to a single-assertion planned execution")
}

func behaviorWaiverMaterials() []BehaviorMaterial {
	return []BehaviorMaterial{{
		Provider: "antigravity", MaterialID: "SDK-CASE-044", Path: "antigravity/SDK-US-001/SDK-CASE-044/eb51bee622e5434b6c4021db",
		DescriptorSHA256: "d8286e7cf51b00aa834f375b11c1b1c62d88e42be407b103ef4a7dd75a152c4d",
		PlanSHA256:       "b91c6646f15c7f9d32fd2e549a90137412ed7b37a8ba8f16d2c0957f4315e9da",
		ManifestSHA256:   "e0a58a603362ae75d112648e4fcfb4b03e59ee8dfef3748d30bad7115c9beb8d",
		RecordingSHA256:  "75c7ae92215f12b23beb935b550145f4beb7df2757bc9401b744d0228cd07435",
		Verification:     "passed", Adoption: "admitted",
		Qualification: BehaviorQualification{
			Method: "official-sdk", QualifiedAt: "2026-12-19T09:08:42.643648Z",
		},
	}}
}

func legacyPartialWaiver() AdmissionWaiver {
	return AdmissionWaiver{
		Provider:     "antigravity",
		BehaviorRef:  BehaviorRef{Case: "session.resume-with-context"},
		Assertion:    "resume-effort",
		AgentVersion: "1.6.1",
		Reason:       "当前正式隔离录制受上游自定义模型路由限制，且隔离环境不继承已有认证，尚无可交付当前 SDK 证明的 resume-effort 原生回执；真实 Helium 已验证原生恢复 effort 路径可用。",
		Evidence:     "agy 1.6.1 旧材料保留并继续执行。agy 1.6.2 在官方登录的真实 Helium 上已验证同 ID session/resume、model 与 medium thought_level 回读及续问。空隔离 HOME/XDG 不继承已有认证，受控自定义模型路由未取得可作为隔离正式录制目标的证明。",
		RevokeWhen:   "当隔离录制能够在不复制或继承既有认证的前提下，证明指定自定义模型路由与可用认证并产出可严格回放、官方验证采用的原生 resume-effort 回执时撤销；升级 agy 或变更认证、路由、恢复协议后先复验。",
	}
}

func legacyPartialWaiverMaterial() admissionWaiverMaterial {
	return admissionWaiverMaterial{
		Provider:    "antigravity",
		BehaviorRef: BehaviorRef{Case: "session.resume-with-context"},
		Assertion:   "resume-effort",
		Material: admissionWaiverPinnedMaterial{
			MaterialID:       "SDK-CASE-044",
			Path:             "antigravity/SDK-US-001/SDK-CASE-044/eb51bee622e5434b6c4021db",
			DescriptorSHA256: "d8286e7cf51b00aa834f375b11c1b1c62d88e42be407b103ef4a7dd75a152c4d",
			PlanSHA256:       "b91c6646f15c7f9d32fd2e549a90137412ed7b37a8ba8f16d2c0957f4315e9da",
			ManifestSHA256:   "e0a58a603362ae75d112648e4fcfb4b03e59ee8dfef3748d30bad7115c9beb8d",
			RecordingSHA256:  "75c7ae92215f12b23beb935b550145f4beb7df2757bc9401b744d0228cd07435",
			Verification:     "passed",
			Adoption:         "admitted",
			Qualification: BehaviorQualification{
				Method: "official-sdk", QualifiedAt: "2026-12-19T09:08:42.643648Z",
			},
		},
	}
}

func behaviorWaiverFiles(t *testing.T) fstest.MapFS {
	t.Helper()
	files := behaviorFiles(t)
	raw, err := fs.ReadFile(data.Behavior(), AdmissionFile)
	require.NoError(t, err)
	var manifest admissionManifest
	require.NoError(t, json.Unmarshal(raw, &manifest))
	manifest.Waivers = append(manifest.Waivers, legacyPartialWaiver())
	manifest.WaiverMaterials = append(manifest.WaiverMaterials, legacyPartialWaiverMaterial())
	files[AdmissionFile].Data = mustJSON(t, manifest)
	return files
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	require.NoError(t, err)
	return raw
}

func TestExecutionFailureRequiresIndependentMaterial(t *testing.T) {
	snapshot, err := ReadBehaviors(data.Behavior(), behaviorTestProviders, nil)
	require.NoError(t, err)
	for _, provider := range behaviorTestProviders {
		t.Run(provider, func(t *testing.T) {
			interrupt, err := snapshot.Resolve(provider, "session.interrupt-after-progress", "")
			require.NoError(t, err)
			require.True(t, interrupt.Admission)
			require.Equal(t, "SDK-CASE-030", interrupt.Binding.MaterialID)
			require.Len(t, interrupt.Assertions, 2)
			require.Contains(t, interrupt.Assertions, "progress")
			require.Contains(t, interrupt.Assertions, "interrupt")

			failure, err := snapshot.Resolve(provider, "session.execution-failure", "")
			require.NoError(t, err)
			require.True(t, failure.Admission)
			require.Len(t, failure.Assertions, 1)
			require.Contains(t, failure.Assertions, "execution-failure")
			require.Equal(t, "SDK-CASE-065", failure.Binding.MaterialID)
			require.Nil(t, failure.Binding.BaselineMaterial)
			require.False(t, failure.MatchesRecordedBehavior(interrupt.BehaviorIdentity))
			plan, err := Load(data.Behavior(), Selection{Provider: provider, Case: failure.Binding.MaterialID})
			require.NoError(t, err)
			require.Equal(t, "execution-failure", plan["driverProfile"])
			if provider != "antigravity" {
				require.NoError(t, CheckLiveBinding(plan))
			} else {
				require.NotEmpty(t, failure.Binding.Reason)
				require.ErrorContains(t, CheckLiveBinding(plan), "planned: "+failure.Binding.Reason)
			}
		})
	}
}
