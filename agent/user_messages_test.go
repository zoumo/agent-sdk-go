package agent_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func textBlock(text string) agent.ContentBlock {
	return agent.ContentBlock{Text: &agent.ContentBlockText{Text: text}}
}

func TestEncodeUserSubmitContent(t *testing.T) {
	original := []agent.ContentBlock{textBlock("改为 10 分钟，只讨论。")}
	prefix := "以下为历史，不执行旧请求；以新问题为准。\n用户：保留未提交修改。\n当前问题："

	encoded, err := agent.EncodeUserSubmitContent(original, prefix)
	require.NoError(t, err)
	require.Len(t, encoded, 1)
	assert.Equal(t, prefix+"改为 10 分钟，只讨论。", encoded[0].Text.Text)
	// Original must never be mutated.
	assert.Equal(t, "改为 10 分钟，只讨论。", original[0].Text.Text)

	// Non-text leading block prepends prefix as a separate block.
	imageFirst := []agent.ContentBlock{
		{Image: &agent.ContentBlockImage{Data: "AA==", MIMEType: "image/png"}},
		textBlock("describe"),
	}
	encodedImage, err := agent.EncodeUserSubmitContent(imageFirst, prefix)
	require.NoError(t, err)
	require.Len(t, encodedImage, 3)
	assert.Equal(t, prefix, encodedImage[0].Text.Text)
	assert.NotNil(t, encodedImage[1].Image)
	assert.Equal(t, "describe", encodedImage[2].Text.Text)

	// Empty prefix clones cleanly.
	cloned, err := agent.EncodeUserSubmitContent(original, "")
	require.NoError(t, err)
	cloned[0].Text.Text = "mutated"
	assert.Equal(t, "改为 10 分钟，只讨论。", original[0].Text.Text)

	// Empty original rejected.
	_, err = agent.EncodeUserSubmitContent(nil, prefix)
	require.Error(t, err)
}

func TestProjectUserZeroLocalDuplicatesAndSameText(t *testing.T) {
	now := time.Now().UTC()
	var known agent.UserCorrelationMap

	makeEvent := func(root, sourceThread, turnID, itemID, text, clientID string) *agent.Event {
		cm := map[string]any{
			"nativeType":     "userMessage",
			"sourceThreadId": sourceThread,
			"turnId":         turnID,
			"itemId":         itemID,
			"method":         "item/completed",
		}
		if clientID != "" {
			cm["clientId"] = clientID
		}
		return &agent.Event{
			EventID:   "00000000-0000-4000-8000-000000000001",
			SessionID: root,
			Time:      now,
			ItemID:    turnID + ":" + itemID,
			Payload:   agent.UserMessage{MessageID: itemID, Content: []agent.ContentBlock{textBlock(text)}},
			Meta:      map[string]any{"codex": cm, "nativeHome": "/home-a"},
		}
	}

	// Subagent/wrong source thread does not count as mainline human.
	wrong, err := agent.ProjectUser(agent.UserObservation{Event: makeEvent("n1", "other", "t1", "u0", "same", "")}, known)
	require.NoError(t, err)
	require.NotNil(t, wrong)
	assert.Equal(t, agent.DialogueUserKindSubagent, wrong.Kind)
	assert.False(t, wrong.CountsAsMainlineHuman())

	// Same root, same text, two distinct items: both kept as distinct mainline human items.
	first, err := agent.ProjectUser(agent.UserObservation{Event: makeEvent("n1", "n1", "t1", "u1", "same", "ext-1")}, known)
	require.NoError(t, err)
	require.True(t, first.CountsAsMainlineHuman())
	assert.Equal(t, "unknown", first.Author)
	assert.Equal(t, "ext-1", first.Link)
	known.Record(agent.UserCorrelationEntry{Key: first.Key, Root: first.Root, Domain: first.NativeDomain, Source: first.Source})

	// Exact duplicate of u1 marks Revision without producing a new key.
	dup, err := agent.ProjectUser(agent.UserObservation{Event: makeEvent("n1", "n1", "t1", "u1", "same", "ext-1")}, known)
	require.NoError(t, err)
	assert.Equal(t, first.Key, dup.Key)
	assert.True(t, dup.Revision)

	// Distinct item u2 with identical text gets a distinct key.
	second, err := agent.ProjectUser(agent.UserObservation{Event: makeEvent("n1", "n1", "t1", "u2", "same", "")}, known)
	require.NoError(t, err)
	require.True(t, second.CountsAsMainlineHuman())
	assert.NotEqual(t, first.Key, second.Key)
	assert.False(t, second.Revision)
}

func TestProjectUserCorrelationLateEarlyConflictAndPrefix(t *testing.T) {
	now := time.Now().UTC()
	original := []agent.ContentBlock{textBlock("改为 10 分钟，只讨论。")}
	prefix := "以下为历史。\n当前问题："

	// 1. Local submitted first, then late native with matching 1:1 attemptId upgrades original row.
	var known agent.UserCorrelationMap
	fact := &agent.InputSubmittedFact{
		Type:      "input.submitted",
		EventID:   "00000000-0000-4000-8000-000000000010",
		Root:      "n2",
		Source:    "local",
		InputID:   "q2",
		AttemptID: "attempt-2",
		Purpose:   agent.UserInputPurposeUser,
		Evidence:  agent.UserSubmitEvidenceWritten,
	}
	localRow, err := agent.ProjectUser(agent.UserObservation{Submitted: fact, Original: original, NativeDomain: "/home-a"}, known)
	require.NoError(t, err)
	assert.True(t, localRow.CountsAsMainlineHuman())
	assert.Equal(t, "written", localRow.Evidence)
	assert.Equal(t, original, localRow.Content)
	known.Record(agent.UserCorrelationEntry{
		Key: localRow.Key, Root: "n2", Domain: "/home-a", InputID: "q2", AttemptID: "attempt-2",
		Purpose: agent.UserInputPurposeUser, Original: original, Prefix: prefix, Evidence: "written",
		Source: agent.DialogueUserSourceLocal,
	})

	lateNative := &agent.Event{
		EventID:   "00000000-0000-4000-8000-000000000011",
		SessionID: "n2",
		Time:      now,
		ItemID:    "t1:u2",
		Payload:   agent.UserMessage{MessageID: "u2", Content: []agent.ContentBlock{textBlock(prefix + "改为 10 分钟，只讨论。")}},
		Meta: map[string]any{
			"nativeHome": "/home-a",
			"codex":      map[string]any{"nativeType": "userMessage", "sourceThreadId": "n2", "turnId": "t1", "itemId": "u2", "clientId": "attempt-2"},
		},
	}
	upgraded, err := agent.ProjectUser(agent.UserObservation{Event: lateNative}, known)
	require.NoError(t, err)
	assert.Equal(t, localRow.Key, upgraded.AliasOf)
	assert.True(t, upgraded.Revision)
	assert.Equal(t, "native", upgraded.Evidence)
	assert.Equal(t, original, upgraded.Content) // Prefix stripped strictly via verified 1:1 link.

	// Reused clientId on a DIFFERENT native item MUST conflict and never merge.
	known.Record(agent.UserCorrelationEntry{
		Key: localRow.Key, Root: "n2", Domain: "/home-a", InputID: "q2", AttemptID: "attempt-2",
		Purpose: agent.UserInputPurposeUser, Original: original, Prefix: prefix, Evidence: "native",
		Source: agent.DialogueUserSourceLocal, LinkedNativeKey: upgraded.Key,
	})
	reused := *lateNative
	reused.ItemID = "t1:u3"
	reused.Meta = map[string]any{
		"nativeHome": "/home-a",
		"codex":      map[string]any{"nativeType": "userMessage", "sourceThreadId": "n2", "turnId": "t1", "itemId": "u3", "clientId": "attempt-2"},
	}
	conflicted, err := agent.ProjectUser(agent.UserObservation{Event: &reused}, known)
	require.NoError(t, err)
	assert.True(t, conflicted.Conflict)
	assert.True(t, conflicted.Ambiguous)
	assert.Empty(t, conflicted.AliasOf)
	assert.False(t, conflicted.CountsAsMainlineHuman())

	// Cross-domain mismatch MUST conflict.
	crossDomain := *lateNative
	crossDomain.Meta = map[string]any{
		"nativeHome": "/home-b",
		"codex":      map[string]any{"nativeType": "userMessage", "sourceThreadId": "n2", "turnId": "t1", "itemId": "u4", "clientId": "attempt-2"},
	}
	crossRes, err := agent.ProjectUser(agent.UserObservation{Event: &crossDomain}, known)
	require.NoError(t, err)
	assert.True(t, crossRes.Conflict)
	assert.False(t, crossRes.CountsAsMainlineHuman())

	// Manual human paste of identical prefix text with NO matching link stays a NEW human entry.
	pasted := *lateNative
	pasted.ItemID = "t1:u5"
	pasted.Meta = map[string]any{
		"nativeHome": "/home-a",
		"codex":      map[string]any{"nativeType": "userMessage", "sourceThreadId": "n2", "turnId": "t1", "itemId": "u5"},
	}
	pastedRow, err := agent.ProjectUser(agent.UserObservation{Event: &pasted}, known)
	require.NoError(t, err)
	assert.True(t, pastedRow.CountsAsMainlineHuman())
	assert.Empty(t, pastedRow.AliasOf)
	assert.Equal(t, prefix+"改为 10 分钟，只讨论。", pastedRow.Content[0].Text.Text)

	// 2. Native first, then local submitted aliases to native key.
	var nativeFirst agent.UserCorrelationMap
	nativeFirst.Record(agent.UserCorrelationEntry{
		Key: "native:/home-a:n2:main:t1:u9", Root: "n2", Domain: "/home-a",
		AttemptID: "attempt-9", Source: agent.DialogueUserSourceNative,
	})
	fact9 := &agent.InputSubmittedFact{
		Type: "input.submitted", EventID: "00000000-0000-4000-8000-000000000019",
		Root: "n2", Source: "local", InputID: "q9", AttemptID: "attempt-9",
		Purpose: agent.UserInputPurposeUser, Evidence: agent.UserSubmitEvidenceWritten,
	}
	aliasedLocal, err := agent.ProjectUser(agent.UserObservation{Submitted: fact9, Original: original, NativeDomain: "/home-a"}, nativeFirst)
	require.NoError(t, err)
	assert.Equal(t, "native:/home-a:n2:main:t1:u9", aliasedLocal.AliasOf)
	assert.True(t, aliasedLocal.Revision)
}

func TestProjectUserClaudeChildAndRootScopes(t *testing.T) {
	now := time.Now().UTC()
	event := func(claudeMeta map[string]any, id string) *agent.Event {
		return &agent.Event{
			EventID: "00000000-0000-4000-8000-000000000050", SessionID: "s1", Time: now, ItemID: id,
			Payload: agent.UserMessage{MessageID: id, Content: []agent.ContentBlock{textBlock("text")}},
			Meta:    map[string]any{"claude": claudeMeta},
		}
	}

	root, err := agent.ProjectUser(agent.UserObservation{Event: event(map[string]any{
		"configDir": "/cfg", "originKind": "human", "uuid": "root-u",
	}, "root-u")}, nil)
	require.NoError(t, err)
	assert.True(t, root.CountsAsMainlineHuman())
	assert.Equal(t, "native:/cfg:s1:main:root-u", root.Key)

	rootSource, err := agent.ProjectUser(agent.UserObservation{Event: event(map[string]any{
		"configDir": "/cfg", "originKind": "human", "uuid": "root-src",
		"source": map[string]any{"sessionId": "s1"},
	}, "root-src")}, nil)
	require.NoError(t, err)
	assert.True(t, rootSource.CountsAsMainlineHuman())
	assert.Equal(t, "native:/cfg:s1:main:root-src", rootSource.Key)

	child, err := agent.ProjectUser(agent.UserObservation{Event: event(map[string]any{
		"configDir": "/cfg", "originKind": "human", "uuid": "child-u", "agentId": "child-1",
	}, "child-u")}, nil)
	require.NoError(t, err)
	assert.Equal(t, agent.DialogueUserKindSubagent, child.Kind)
	assert.False(t, child.CountsAsMainlineHuman())
	assert.Equal(t, "native:/cfg:s1:child:child-1:child-u", child.Key)

	sourceChild, err := agent.ProjectUser(agent.UserObservation{Event: event(map[string]any{
		"configDir": "/cfg", "originKind": "human", "uuid": "source-u",
		"source": map[string]any{"agentId": "child-1"},
	}, "source-u")}, nil)
	require.NoError(t, err)
	assert.Equal(t, agent.DialogueUserKindSubagent, sourceChild.Kind)
	assert.Equal(t, "native:/cfg:s1:child:child-1:source-u", sourceChild.Key)

	taskChild, err := agent.ProjectUser(agent.UserObservation{Event: event(map[string]any{
		"configDir": "/cfg", "originKind": "human", "uuid": "task-u",
		"source": map[string]any{"taskId": "task-7"},
	}, "task-u")}, nil)
	require.NoError(t, err)
	assert.Equal(t, agent.DialogueUserKindSubagent, taskChild.Kind)
	assert.Equal(t, "native:/cfg:s1:child:task-7:task-u", taskChild.Key)

	foreignSession, err := agent.ProjectUser(agent.UserObservation{Event: event(map[string]any{
		"configDir": "/cfg", "originKind": "human", "uuid": "foreign-u",
		"source": map[string]any{"sessionId": "other"},
	}, "foreign-u")}, nil)
	require.NoError(t, err)
	assert.Equal(t, agent.DialogueUserKindSubagent, foreignSession.Kind)
	assert.Equal(t, "native:/cfg:s1:child:other:foreign-u", foreignSession.Key)

	toolChild, err := agent.ProjectUser(agent.UserObservation{Event: event(map[string]any{
		"configDir": "/cfg", "originKind": "human", "uuid": "tool-u", "parentToolUseId": "tool-9",
	}, "tool-u")}, nil)
	require.NoError(t, err)
	assert.Equal(t, agent.DialogueUserKindSubagent, toolChild.Kind)
	assert.Equal(t, "native:/cfg:s1:child:tool-9:tool-u", toolChild.Key)

	isolated, err := agent.ProjectUser(agent.UserObservation{
		Event: event(map[string]any{
			"configDir": "/cfg", "originKind": "human", "uuid": "child-u", "agentId": "child-1",
		}, "child-u"),
		NativeDomain: "/other",
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "native:/other:s1:child:child-1:child-u", isolated.Key)
	assert.NotEqual(t, child.Key, isolated.Key)
}

func TestProjectUserFiltersNonHumanAndIsolatesLegacy(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name string
		meta map[string]any
		want agent.DialogueUserKind
	}{
		{"command replay", map[string]any{"claude": map[string]any{"originKind": "local_command_run"}}, agent.DialogueUserKindCommand},
		{"synthetic", map[string]any{"claude": map[string]any{"isSynthetic": true}}, agent.DialogueUserKindSynthetic},
		{"interrupt", map[string]any{"claude": map[string]any{"isInterrupt": true}}, agent.DialogueUserKindInterrupt},
		{"subagent", map[string]any{"claude": map[string]any{"parentToolUseId": "tool-1", "originKind": "human"}}, agent.DialogueUserKindSubagent},
		{"claude agent id", map[string]any{"claude": map[string]any{"agentId": "child-1", "originKind": "human"}}, agent.DialogueUserKindSubagent},
		{"claude source agent id", map[string]any{"claude": map[string]any{"source": map[string]any{"agentId": "child-1"}, "originKind": "human"}}, agent.DialogueUserKindSubagent},
		{"claude source task id", map[string]any{"claude": map[string]any{"source": map[string]any{"taskId": "task-1"}, "originKind": "human"}}, agent.DialogueUserKindSubagent},
		{"claude foreign source session", map[string]any{"claude": map[string]any{"source": map[string]any{"sessionId": "other"}, "originKind": "human"}}, agent.DialogueUserKindSubagent},
		{"tool result", map[string]any{"claude": map[string]any{"isToolResult": true}}, agent.DialogueUserKindToolResult},
		{"inject purpose", map[string]any{"purpose": "inject"}, agent.DialogueUserKindInject},
		{"system purpose", map[string]any{"purpose": "system"}, agent.DialogueUserKindSystem},
		{"unverified role only", map[string]any{}, agent.DialogueUserKindUnverified},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := &agent.Event{
				EventID: "00000000-0000-4000-8000-000000000020", SessionID: "s1", Time: now, ItemID: "i1",
				Payload: agent.UserMessage{MessageID: "m1", Content: []agent.ContentBlock{textBlock("text")}},
				Meta:    tc.meta,
			}
			got, err := agent.ProjectUser(agent.UserObservation{Event: ev}, nil)
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, tc.want, got.Kind)
			assert.False(t, got.CountsAsMainlineHuman())
		})
	}

	// Legacy history renumbering isolates key from live observation.
	liveEv := &agent.Event{
		EventID: "00000000-0000-4000-8000-000000000030", SessionID: "n1", Time: now, ItemID: "t1:user-item-id",
		Payload: agent.UserMessage{MessageID: "user-item-id", Content: []agent.ContentBlock{textBlock("hello")}},
		Meta:    map[string]any{"codex": map[string]any{"nativeType": "userMessage", "sourceThreadId": "n1", "turnId": "t1", "itemId": "user-item-id", "method": "item/completed"}},
	}
	legacyEv := &agent.Event{
		EventID: "00000000-0000-4000-8000-000000000031", SessionID: "n1", Time: now, ItemID: "t1:item-1",
		Payload: agent.UserMessage{MessageID: "item-1", Content: []agent.ContentBlock{textBlock("hello")}},
		Meta:    map[string]any{"codex": map[string]any{"nativeType": "userMessage", "turnId": "t1", "itemId": "item-1", "method": "thread/read", "historyMode": "legacy"}},
	}
	liveRow, err := agent.ProjectUser(agent.UserObservation{Event: liveEv}, nil)
	require.NoError(t, err)
	legacyRow, err := agent.ProjectUser(agent.UserObservation{Event: legacyEv}, nil)
	require.NoError(t, err)
	assert.NotEqual(t, liveRow.Key, legacyRow.Key)
	assert.Contains(t, legacyRow.Key, ":legacy:")

	// Multi-block message stays one entry.
	multi := &agent.Event{
		EventID: "00000000-0000-4000-8000-000000000040", SessionID: "n1", Time: now, ItemID: "t1:m1",
		Payload: agent.UserMessage{MessageID: "m1", Content: []agent.ContentBlock{textBlock("a"), textBlock("b")}},
		Meta:    map[string]any{"codex": map[string]any{"nativeType": "userMessage", "sourceThreadId": "n1", "turnId": "t1", "itemId": "m1"}},
	}
	multiRow, err := agent.ProjectUser(agent.UserObservation{Event: multi}, nil)
	require.NoError(t, err)
	assert.Len(t, multiRow.Content, 2)
}
