package interactionledger_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
)

func TestRegistryPublicationAndNativeIDReuse(t *testing.T) {
	registry := interactionledger.NewRegistry[*interactionledger.Entry]("test-")
	first := new(interactionledger.Entry)
	oldRef, err := registry.Register("native", first)
	require.NoError(t, err)
	_, err = registry.Register("native", new(interactionledger.Entry))
	require.Error(t, err)
	require.Same(t, first, registry.ByNative("native"))
	require.Nil(t, registry.Published(oldRef))
	require.Empty(t, registry.Pending())

	registry.Publish(oldRef)
	require.Same(t, first, registry.Published(oldRef))
	require.Equal(t, []*interactionledger.Entry{first}, registry.Pending())
	require.True(t, first.Claim())
	require.True(t, first.CompleteSent(agent.InteractionAnswered))
	require.Empty(t, registry.Pending())
	require.Same(t, first, registry.ByNative("native"))
	require.Equal(t, []*interactionledger.Entry{first}, registry.Take(nil))

	second := new(interactionledger.Entry)
	newRef, err := registry.Register("native", second)
	require.NoError(t, err)
	require.NotEqual(t, oldRef, newRef)
	registry.Remove(oldRef)
	registry.Publish(oldRef)
	require.Nil(t, registry.Published(oldRef))
	require.Same(t, second, registry.ByNative("native"))
	require.Empty(t, registry.Pending())
	registry.Publish(newRef)
	require.Equal(t, []*interactionledger.Entry{second}, registry.Pending())
}

func TestRegistryUsesRegistrationOrderForPendingAndSelectiveDrain(t *testing.T) {
	var registry interactionledger.Registry[*interactionledger.Entry]
	first, second, third := new(interactionledger.Entry), new(interactionledger.Entry), new(interactionledger.Entry)
	for index, entry := range []*interactionledger.Entry{first, second, third} {
		_, err := registry.Register([]string{"one", "two", "three"}[index], entry)
		require.NoError(t, err)
	}
	for _, entry := range []*interactionledger.Entry{third, second, first} {
		registry.Publish(entry.Ref())
	}
	require.Equal(t, []*interactionledger.Entry{first, second, third}, registry.Pending())
	require.Equal(t, []*interactionledger.Entry{first, third}, registry.Take(func(entry *interactionledger.Entry) bool {
		return entry != second
	}))
	require.Nil(t, registry.ByNative("one"))
	require.Nil(t, registry.ByNative("three"))
	require.Equal(t, []*interactionledger.Entry{second}, registry.Pending())
}
