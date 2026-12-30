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

func TestUserSubmitIdentityAndPurpose(t *testing.T) {
	req := agent.UserSubmitRequest{
		InputID: "q", AttemptID: "A0100000-0000-4000-8000-000000000001", Purpose: agent.UserInputPurposeUser,
		Original: []agent.ContentBlock{textBlock("ask")},
	}
	fact := agent.InputSubmittedFact{
		Type: "input.submitted", EventID: "00000000-0000-4000-8000-000000000002", Root: "root", Source: "local",
		InputID: req.InputID, AttemptID: req.AttemptID, Purpose: req.Purpose, Evidence: agent.UserSubmitEvidenceAccepted,
	}
	project := func(f agent.InputSubmittedFact) (*agent.DialogueUser, error) {
		return agent.ProjectUser(agent.UserObservation{Submitted: &f, Original: req.Original}, nil)
	}
	require.NoError(t, req.Validate())
	row, err := project(fact)
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, req.AttemptID, row.Link)
	for _, id := range []string{"", "attempt-1", "00000000-0000-4000-8000-00000000000g", "000000000000-4000-8000-0000000000000"} {
		badReq, badFact := req, fact
		badReq.AttemptID, badFact.AttemptID = id, id
		assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(badReq.Validate()), id)
		got, err := project(badFact)
		assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err), id)
		assert.Nil(t, got)
	}
	for _, purpose := range []agent.UserInputPurpose{"", "other", agent.UserInputPurposeContext, agent.UserInputPurposeCommand, agent.UserInputPurposeInternal} {
		req.Purpose, fact.Purpose = purpose, purpose
		if purpose == "" || purpose == "other" {
			assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(req.Validate()))
		} else {
			assert.NoError(t, req.Validate())
		}
		got, err := project(fact)
		assert.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err), string(purpose))
		assert.Nil(t, got)
	}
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

	// Root provenance proves visibility. A bare client ID adds no proof of purpose.
	first, err := agent.ProjectUser(agent.UserObservation{Event: makeEvent("n1", "n1", "t1", "u1", "same", "ext-1")}, known)
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.Equal(t, agent.DialogueUserKindUnverified, first.Kind)
	assert.False(t, first.CountsAsMainlineHuman())
	assert.Empty(t, first.InputID)
	assert.Empty(t, first.AliasOf)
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
	require.NotNil(t, second)
	assert.Equal(t, agent.DialogueUserKindUnverified, second.Kind)
	assert.False(t, second.CountsAsMainlineHuman())
	assert.Equal(t, first.Content, second.Content)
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
		AttemptID: "00000000-0000-4000-8000-000000000002",
		Purpose:   agent.UserInputPurposeUser,
		Evidence:  agent.UserSubmitEvidenceWritten,
	}
	localRow, err := agent.ProjectUser(agent.UserObservation{Submitted: fact, Original: original, NativeDomain: "/home-a"}, known)
	require.NoError(t, err)
	assert.True(t, localRow.CountsAsMainlineHuman())
	assert.Equal(t, "written", localRow.Evidence)
	assert.Equal(t, original, localRow.Content)
	known.Record(agent.UserCorrelationEntry{
		Key: localRow.Key, Root: "n2", Domain: "/home-a", InputID: "q2", AttemptID: "00000000-0000-4000-8000-000000000002",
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
			"codex":      map[string]any{"nativeType": "userMessage", "sourceThreadId": "n2", "turnId": "t1", "itemId": "u2", "clientId": "00000000-0000-4000-8000-000000000002"},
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
		Key: localRow.Key, Root: "n2", Domain: "/home-a", InputID: "q2", AttemptID: "00000000-0000-4000-8000-000000000002",
		Purpose: agent.UserInputPurposeUser, Original: original, Prefix: prefix, Evidence: "native",
		Source: agent.DialogueUserSourceLocal, LinkedNativeKey: upgraded.Key,
	})
	reused := *lateNative
	reused.ItemID = "t1:u3"
	reused.Meta = map[string]any{
		"nativeHome": "/home-a",
		"codex":      map[string]any{"nativeType": "userMessage", "sourceThreadId": "n2", "turnId": "t1", "itemId": "u3", "clientId": "00000000-0000-4000-8000-000000000002"},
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
		"codex":      map[string]any{"nativeType": "userMessage", "sourceThreadId": "n2", "turnId": "t1", "itemId": "u4", "clientId": "00000000-0000-4000-8000-000000000002"},
	}
	crossRes, err := agent.ProjectUser(agent.UserObservation{Event: &crossDomain}, known)
	require.NoError(t, err)
	assert.True(t, crossRes.Conflict)
	assert.False(t, crossRes.CountsAsMainlineHuman())

	// A pasted wrapper stays visible. The host can confirm an independent
	// human input at this native key without claiming a local submission.
	pasted := *lateNative
	pasted.ItemID = "t1:u5"
	pasted.Meta = map[string]any{
		"nativeHome": "/home-a",
		"codex":      map[string]any{"nativeType": "userMessage", "sourceThreadId": "n2", "turnId": "t1", "itemId": "u5"},
	}
	pastedRow, err := agent.ProjectUser(agent.UserObservation{Event: &pasted}, known)
	require.NoError(t, err)
	assert.False(t, pastedRow.CountsAsMainlineHuman())
	assert.Equal(t, agent.DialogueUserKindUnverified, pastedRow.Kind)
	assert.Empty(t, pastedRow.AliasOf)
	assert.Equal(t, prefix+"改为 10 分钟，只讨论。", pastedRow.Content[0].Text.Text)
	known.Record(agent.UserCorrelationEntry{
		Key: pastedRow.Key, Root: pastedRow.Root, Domain: pastedRow.NativeDomain,
		Source: agent.DialogueUserSourceNative, Purpose: agent.UserInputPurposeUser, Original: pastedRow.Content,
	})
	confirmed, err := agent.ProjectUser(agent.UserObservation{Event: &pasted}, known)
	require.NoError(t, err)
	assert.True(t, confirmed.CountsAsMainlineHuman())
	assert.True(t, confirmed.Revision)
	assert.Equal(t, pastedRow.Key, confirmed.Key)
	assert.Equal(t, pastedRow.Content, confirmed.Content)
	assert.Empty(t, confirmed.AliasOf)
	assert.Empty(t, confirmed.InputID)
	// Verifying an independent author must not freeze a previous version of the text.
	pasted.Payload = agent.UserMessage{MessageID: "u5", Content: []agent.ContentBlock{textBlock("edited paste")}}
	edited, err := agent.ProjectUser(agent.UserObservation{Event: &pasted}, known)
	require.NoError(t, err)
	require.True(t, edited.Revision)
	assert.True(t, edited.CountsAsMainlineHuman())
	assert.Equal(t, confirmed.Key, edited.Key)
	assert.Equal(t, "edited paste", edited.Content[0].Text.Text)
	assert.Empty(t, edited.AliasOf)

	// 2. Native first, then local submitted aliases to native key.
	var nativeFirst agent.UserCorrelationMap
	nativeFirst.Record(agent.UserCorrelationEntry{
		Key: "native:/home-a:n2:main:t1:u9", Root: "n2", Domain: "/home-a",
		AttemptID: "00000000-0000-4000-8000-000000000009", Source: agent.DialogueUserSourceNative,
	})
	fact9 := &agent.InputSubmittedFact{
		Type: "input.submitted", EventID: "00000000-0000-4000-8000-000000000019",
		Root: "n2", Source: "local", InputID: "q9", AttemptID: "00000000-0000-4000-8000-000000000009",
		Purpose: agent.UserInputPurposeUser, Evidence: agent.UserSubmitEvidenceWritten,
	}
	aliasedLocal, err := agent.ProjectUser(agent.UserObservation{Submitted: fact9, Original: original, NativeDomain: "/home-a"}, nativeFirst)
	require.NoError(t, err)
	assert.Equal(t, "native:/home-a:n2:main:t1:u9", aliasedLocal.AliasOf)
	assert.True(t, aliasedLocal.Revision)

	// A verified non-human purpose contradicts the late local user fact.
	entry, ok := nativeFirst.ByAttempt(fact9.Root, fact9.AttemptID)
	require.True(t, ok)
	entry.Purpose = agent.UserInputPurposeInternal
	nativeFirst.Record(entry)
	mismatch, err := agent.ProjectUser(agent.UserObservation{Submitted: fact9, Original: original, NativeDomain: "/home-a"}, nativeFirst)
	require.NoError(t, err)
	assert.True(t, mismatch.Conflict)
	assert.True(t, mismatch.Ambiguous)
	assert.Empty(t, mismatch.AliasOf)
	assert.False(t, mismatch.CountsAsMainlineHuman())
}

func TestProjectUserKeepsVerifiedPurposeOnRevision(t *testing.T) {
	const attempt = "00000000-0000-4000-8000-000000000025"
	meta := map[string]any{"nativeType": "userMessage", "turnId": "t", "itemId": "i", "method": "thread/resume"}
	ev := &agent.Event{
		SessionID: "root", ItemID: "t:i", Meta: map[string]any{"codex": meta},
		Payload: agent.UserMessage{MessageID: "i", Content: []agent.ContentBlock{textBlock("same")}},
	}
	obs := agent.UserObservation{Event: ev, NativeDomain: "/home", AuthoritativeHistory: true}
	var known agent.UserCorrelationMap
	pending := agent.UserCorrelationEntry{
		Key: "local:/home:root:q", Root: "root", Domain: "/home", InputID: "q", AttemptID: attempt,
		Source: agent.DialogueUserSourceLocal, Purpose: agent.UserInputPurposeInternal,
		Original: []agent.ContentBlock{textBlock("same")},
	}
	known.Record(pending)
	unlinked, err := agent.ProjectUser(obs, known)
	require.NoError(t, err)
	require.NotNil(t, unlinked)
	assert.Equal(t, agent.DialogueUserKindUnverified, unlinked.Kind)
	assert.False(t, unlinked.CountsAsMainlineHuman())
	assert.Empty(t, unlinked.InputID)
	assert.Empty(t, unlinked.AliasOf)
	stored, ok := known.ByAttempt("root", attempt)
	require.True(t, ok)
	assert.Equal(t, pending, stored)

	meta["clientId"] = attempt
	linked, err := agent.ProjectUser(obs, known)
	require.NoError(t, err)
	require.Equal(t, agent.DialogueUserKindSynthetic, linked.Kind)
	assert.Equal(t, pending.Key, linked.AliasOf)
	pending.LinkedNativeKey = linked.Key
	known.Record(pending)
	delete(meta, "clientId")
	ev.Payload = agent.UserMessage{MessageID: "i", Content: []agent.ContentBlock{textBlock("new wrapper")}}
	weak, err := agent.ProjectUser(obs, known)
	require.NoError(t, err)
	assert.Equal(t, linked, weak)
	meta["clientId"] = "different"
	conflict, err := agent.ProjectUser(obs, known)
	require.NoError(t, err)
	assert.True(t, conflict.Conflict)
	assert.True(t, conflict.Ambiguous)
	assert.False(t, conflict.CountsAsMainlineHuman())
	assert.Empty(t, conflict.AliasOf)
}

func TestProjectUserKeySegments(t *testing.T) {
	native := func(domain, root, child, turn, item, mode string) string {
		t.Helper()
		ev := &agent.Event{
			SessionID: root, ItemID: "irrelevant", Payload: agent.UserMessage{MessageID: item, Content: []agent.ContentBlock{textBlock("same")}},
			Meta: map[string]any{"codex": map[string]any{"sourceThreadId": child, "turnId": turn, "itemId": item, "method": "thread/read", "historyMode": mode}},
		}
		row, err := agent.ProjectUser(agent.UserObservation{Event: ev, NativeDomain: domain}, nil)
		require.NoError(t, err)
		return row.Key
	}
	local := func(domain, root, intent string) string {
		t.Helper()
		fact := agent.InputSubmittedFact{
			Type: "input.submitted", Root: root, Source: "local", InputID: intent,
			EventID: "00000000-0000-4000-8000-000000000003", AttemptID: "00000000-0000-4000-8000-000000000004",
			Purpose: agent.UserInputPurposeUser, Evidence: agent.UserSubmitEvidenceWritten,
		}
		row, err := agent.ProjectUser(agent.UserObservation{Submitted: &fact, Original: []agent.ContentBlock{textBlock("same")}, NativeDomain: domain}, nil)
		require.NoError(t, err)
		return row.Key
	}
	keys := []string{
		native("d", "r", "", "x:y", "z", ""), native("d", "r", "", "x", "y:z", ""),
		native("d", "r", "", "x%3Ay", "z", ""), native("d", "r", "", "x", "y%3Az", ""),
		native("d:r", "s", "", "x", "z", ""), native("d", "r:s", "", "x", "z", ""),
		native("", "d", "", "main", "z", ""), native("d", "main", "", "", "z", ""),
		native("d", "r", "c:d", "x", "z", ""), native("d", "r", "c", "d:x", "z", ""),
		native("d", "r", "", "legacy", "z", ""), native("d", "r", "", "", "z", "legacy"),
		native("d", "r", "", "x", "z", "legacy"), native("d", "r", "", "x", "z", ""), native("d", "r", "main", "x", "z", ""),
		local("d", "r:s", "q"), local("d", "r", "s:q"), local("d:r", "s", "q"), local("d", "r%3As", "q"),
		local("", "d:r", "q"), local("d", "r", "q"),
	}
	seen := make(map[string]int)
	for i, key := range keys {
		if j, ok := seen[key]; ok {
			t.Errorf("coordinates %d and %d collided at %q", j, i, key)
		}
		seen[key] = i
	}
	assert.Equal(t, keys[0], native("d", "r", "r", "x:y", "z", "paginated"))
	assert.Equal(t, "native:d:r:main:x:z", native("d", "r", "", "x", "z", ""))
	assert.Equal(t, "local:d:r:q", local("d", "r", "q"))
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
