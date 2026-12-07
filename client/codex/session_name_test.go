package codex

import (
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionNameRejectsInvalidOrClosedBeforeDispatch(t *testing.T) {
	client := newClient(DefaultLimits())
	client.ready = true
	client.transport = newPipeTestTransport(io.Discard)
	session := &Session{client: client, root: "main"}
	for _, test := range []struct {
		name  string
		value string
	}{
		{"empty", ""},
		{"whitespace", " \t\u3000"},
		{"invalid_utf8", "\xff"},
		{"nul", "会话\x00标题"},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.ErrorIs(t, session.SetName(t.Context(), test.value), ErrInvalidInput)
		})
	}
	session.closed = true
	err := session.SetName(t.Context(), "关闭后的 标题")
	var call *CallError
	require.ErrorAs(t, err, &call)
	assert.ErrorIs(t, err, ErrClosed)
	assert.Equal(t, NotSent, call.Dispatch)
	assert.Empty(t, client.queue)
}
