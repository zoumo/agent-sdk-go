package types_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

var _ []types.ThreadTurnsListTurn = types.ThreadTurnsListResponse{}.Data

func TestTurnOutputSchemaArbitraryJSON(t *testing.T) {
	// outputSchema is an annotation-only JSON schema node in the official pin;
	// it accepts arbitrary JSON rather than an invented typed schema object.
	for _, value := range []string{`null`, `false`, `7`, `"value"`, `[]`, `{"type":"object","future":9007199254740993}`} {
		t.Run(value, func(t *testing.T) {
			raw := `{"threadId":"thread","input":[],"outputSchema":` + value + `}`
			var p types.TurnStartParams
			require.NoError(t, json.Unmarshal([]byte(raw), &p))
			require.True(t, p.OutputSchema.IsSet(), "outputSchema omitted")
			if value == "null" {
				assert.True(t, p.OutputSchema.IsNull(), "null lost")
			} else {
				got, ok := p.OutputSchema.Get()
				require.True(t, ok, "opaque value missing")
				assert.Equal(t, value, string(got), "opaque value changed")
			}
			encoded, err := json.Marshal(p)
			require.NoError(t, err)
			var fields map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(encoded, &fields))
			assert.Equal(t, value, string(fields["outputSchema"]), "round trip: %s", encoded)
		})
	}
	t.Run("omitted", func(t *testing.T) {
		encoded, err := json.Marshal(types.TurnStartParams{ThreadID: "thread"})
		require.NoError(t, err)
		var fields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(encoded, &fields))
		assert.NotContains(t, fields, "outputSchema", "omitted schema became present")
		assert.Equal(t, "[]", string(fields["input"]), "native input array lost")
	})
}

func TestTurnNotificationRequiredNativeFields(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		value     any
	}{
		{"turn-completed", `{"threadId":"x","turn":{"id":"x","items":[]}}`, new(types.TurnCompletedNotification)},
		{"item-started", `{"threadId":"x","turnId":"x","item":{"type":"future"}}`, new(types.ItemStartedNotification)},
		{"item-completed", `{"threadId":"x","turnId":"x","completedAtMs":null,"item":{"type":"future"}}`, new(types.ItemCompletedNotification)},
		{"delta", `{"threadId":"x","turnId":"x","itemId":"x","delta":null}`, new(types.AgentMessageDeltaNotification)},
		{"error", `{"threadId":"x","turnId":"x","error":{"message":"x"}}`, new(types.ErrorNotification)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			{
				err := json.Unmarshal([]byte(tc.raw), tc.value)
				require.Error(t, err,
					"malformed native payload accepted")
			}
		})
	}
}

func TestNativeTurnAndPageEntry(t *testing.T) {
	for _, test := range []struct {
		name, fields, pageFields string
		clientTurnID             types.Optional[string]
		metadata                 types.Optional[types.ThreadTurnMetadataPage]
	}{
		{name: "older turn"},
		{
			name: "null fields", fields: `,"clientTurnId":null`, pageFields: `,"metadata":null`,
			clientTurnID: types.Null[string](), metadata: types.Null[types.ThreadTurnMetadataPage](),
		},
		{
			name: "turn with metadata", fields: `,"clientTurnId":"client-turn"`,
			pageFields:   `,"metadata":{"data":[],"nextCursor":null}`,
			clientTurnID: types.Some("client-turn"),
			metadata:     types.Some(types.ThreadTurnMetadataPage{Data: []types.ThreadMetadataEntry{}, NextCursor: types.Null[string]()}),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fields := `{"id":"native-turn","items":[],"status":"completed","future":9007199254740993` + test.fields
			var turn types.Turn
			schemaRoundTrip(t, &turn, fields+`}`)
			assert.Equal(t, "native-turn", turn.ID)
			assert.Equal(t, test.clientTurnID, turn.ClientTurnID)
			assert.Equal(t, map[string]json.RawMessage{"future": json.RawMessage(`9007199254740993`)}, turn.UnknownFields)
			var page types.ThreadTurnsListResponse
			schemaRoundTrip(t, &page, `{"data":[`+fields+test.pageFields+`}],"nextCursor":null}`)
			require.Len(t, page.Data, 1)
			entry := page.Data[0]
			assert.Equal(t, turn.ID, entry.ID)
			assert.Equal(t, test.clientTurnID, entry.ClientTurnID)
			assert.Equal(t, test.metadata, entry.Metadata)
			assert.Equal(t, turn.UnknownFields, entry.UnknownFields)
		})
	}
}

func TestThreadTurnMetadataRecords(t *testing.T) {
	const future = `{"type":"futureRecord","value":9007199254740993}`
	var page types.ThreadTurnsListResponse
	schemaRoundTrip(t, &page, `{"data":[{"id":"native","items":[],"status":"completed","metadata":{
		"data":[
			{"turnId":"native","firstSeenOrdinal":1,"sourceItemId":null,"record":{"type":"webSearch","queries":["q"],"links":[{"url":"https://example.org","title":null}],"extra":9007199254740993}},
			{"turnId":"native","firstSeenOrdinal":2,"record":`+future+`}
		],"nextCursor":"facts"
	}}],"nextCursor":"turns","backwardsCursor":"back"}`)
	require.Len(t, page.Data, 1)
	assert.Equal(t, types.Some("turns"), page.NextCursor)
	assert.Equal(t, types.Some("back"), page.BackwardsCursor)
	metadata, ok := page.Data[0].Metadata.Get()
	require.True(t, ok)
	assert.Equal(t, types.Some("facts"), metadata.NextCursor)
	require.Len(t, metadata.Data, 2)
	search := metadata.Data[0].Record.WebSearch
	require.NotNil(t, search)
	require.Len(t, search.Links, 1)
	assert.True(t, search.Links[0].Title.IsNull())
	assert.Equal(t, "9007199254740993", string(search.UnknownFields["extra"]))
	assert.JSONEq(t, future, string(metadata.Data[1].Record.Unknown))
}

func TestDynamicFunctionOutputSchema(t *testing.T) {
	for _, value := range []string{"omitted", `null`, `false`, `9007199254740993`, `"value"`, `[1,null]`, `{"const":9007199254740993}`} {
		t.Run(value, func(t *testing.T) {
			raw := `{"type":"function","name":"tool","description":"example","inputSchema":{}`
			var want types.Optional[json.RawMessage]
			if value != "omitted" {
				raw += `,"outputSchema":` + value
				want = types.Some(json.RawMessage(value))
				if value == "null" {
					want = types.Null[json.RawMessage]()
				}
			}
			var standalone types.DynamicToolSpec
			var nested types.DynamicToolNamespaceTool
			schemaRoundTrip(t, &standalone, raw+`}`)
			schemaRoundTrip(t, &nested, raw+`}`)
			require.NotNil(t, standalone.Function)
			require.NotNil(t, nested.Function)
			assert.Equal(t, want, standalone.Function.OutputSchema)
			assert.Equal(t, want, nested.Function.OutputSchema)
			assert.Empty(t, standalone.Function.UnknownFields)
			assert.Empty(t, nested.Function.UnknownFields)
		})
	}
}

func TestPromptWellbeingResults(t *testing.T) {
	var moderation types.AgentMessageModeration
	schemaRoundTrip(t, &moderation, `{"moderated":false}`)
	assert.False(t, moderation.PromptWellbeingResults.IsSet())
	schemaRoundTrip(t, &moderation, `{"moderated":false,"promptWellbeingResults":null}`)
	assert.True(t, moderation.PromptWellbeingResults.IsNull())
	schemaRoundTrip(t, &moderation, `{"moderated":false,"promptWellbeingResults":[]}`)
	assert.Equal(t, types.Some([]types.PromptWellbeingResult{}), moderation.PromptWellbeingResults)
	schemaRoundTrip(t, &moderation, `{"moderated":false,"promptWellbeingResults":[{"inputItemId":"input","labels":["label"],"scores":{"label":0.5},"future":null}]}`)
	results, ok := moderation.PromptWellbeingResults.Get()
	require.True(t, ok)
	require.Len(t, results, 1)
	assert.Equal(t, "input", results[0].InputItemID)
	assert.Equal(t, json.Number("0.5"), results[0].Scores["label"])
	assert.Equal(t, "null", string(results[0].UnknownFields["future"]))
	assert.Empty(t, moderation.UnknownFields)
}

func TestPromptWellbeingScores(t *testing.T) {
	const prefix = `{"inputItemId":"input","labels":["label"],"scores":{"label":`
	for _, literal := range []string{`1.0`, `0.1234567890123456789`, `-1.20E+03`, `9007199254740993`} {
		t.Run(literal, func(t *testing.T) {
			schemaRoundTrip(t, new(types.PromptWellbeingResult), prefix+literal+`}}`)
		})
	}
	for _, invalid := range []string{`"1.0"`, `null`, `true`, `[]`, `{}`} {
		t.Run(invalid, func(t *testing.T) {
			err := json.Unmarshal([]byte(prefix+invalid+`}}`), new(types.PromptWellbeingResult))
			assert.ErrorContains(t, err, "scores")
		})
	}
	for _, invalid := range []json.Number{"", `"1.0"`, "null", "NaN"} {
		t.Run("marshal["+invalid.String()+"]", func(t *testing.T) {
			_, err := json.Marshal(types.PromptWellbeingResult{Scores: map[string]json.Number{"label": invalid}})
			assert.ErrorContains(t, err, "scores")
		})
	}
}

func TestImageMetadata(t *testing.T) {
	const image = `{"type":"imageGeneration","id":"image","status":"completed","fileId":"saved-image"`
	var item types.ThreadItem
	schemaRoundTrip(t, &item, image+`}`)
	require.NotNil(t, item.ImageGeneration)
	assert.False(t, item.ImageGeneration.ImageMetadata.IsSet())
	schemaRoundTrip(t, &item, image+`,"imageMetadata":{"future":9007199254740993,"empty":null}}`)
	require.NotNil(t, item.ImageGeneration)
	metadata, ok := item.ImageGeneration.ImageMetadata.Get()
	require.True(t, ok)
	assert.Equal(t, "9007199254740993", string(metadata["future"]))
	assert.Equal(t, "null", string(metadata["empty"]))
	assert.Empty(t, item.ImageGeneration.UnknownFields)
	item.ImageGeneration.ImageMetadata = types.Null[map[string]json.RawMessage]()
	_, err := json.Marshal(item)
	require.ErrorContains(t, err, "imageMetadata cannot be null")
	require.ErrorContains(t, json.Unmarshal([]byte(image+`,"imageMetadata":null}`), &item), "imageMetadata cannot be null")
}

func TestNativeKnownFieldConflicts(t *testing.T) {
	unknown := func(key string) map[string]json.RawMessage {
		return map[string]json.RawMessage{key: json.RawMessage(`null`)}
	}
	for _, test := range []struct {
		name, key string
		value     any
	}{
		{"turn", "clientTurnId", types.Turn{UnknownFields: unknown("clientTurnId")}},
		{"entry", "clientTurnId", types.ThreadTurnsListTurn{UnknownFields: unknown("clientTurnId")}},
		{"metadata", "metadata", types.ThreadTurnsListTurn{UnknownFields: unknown("metadata")}},
		{"start", "useSearchMcp", types.ThreadStartParams{UnknownFields: unknown("useSearchMcp")}},
		{"resume", "useSearchMcp", types.ThreadResumeParams{UseSearchMCP: types.Some(false), UnknownFields: unknown("useSearchMcp")}},
		{"standalone", "outputSchema", types.FunctionDynamicToolSpec{UnknownFields: unknown("outputSchema")}},
		{"nested", "outputSchema", types.FunctionDynamicToolNamespaceTool{UnknownFields: unknown("outputSchema")}},
		{"moderation", "promptWellbeingResults", types.AgentMessageModeration{UnknownFields: unknown("promptWellbeingResults")}},
		{"image", "imageMetadata", types.ImageGenerationThreadItem{FileID: types.Some("saved"), UnknownFields: unknown("imageMetadata")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := json.Marshal(test.value)
			require.ErrorContains(t, err, `UnknownFields duplicates known member "`+test.key+`"`)
		})
	}
	var start types.ThreadStartParams
	require.Error(t, json.Unmarshal([]byte(`{"useSearchMcp":false,"useSearchMcp":true}`), &start))
}
