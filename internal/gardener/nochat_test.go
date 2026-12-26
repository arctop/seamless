package gardener

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// Without a chat client, which is how a daemon builds the gardener, Request
// and Split answer ErrNoChat before they read anything, and its words name
// gardener_propose and every operation it files.
func TestNochat_RequestAndSplitNameGardenerPropose(t *testing.T) {
	g := New(nil, nil, nil, nil, nil, Config{}, nil)
	require.False(t, g.CanRequest())

	_, err := g.Request(context.Background(), "archive the old port note", RequestScope{AllProjects: true})
	require.ErrorIs(t, err, ErrNoChat)
	_, err = g.Split(context.Background(), "example-app", "split by platform")
	require.ErrorIs(t, err, ErrNoChat)

	msg := ErrNoChat.Error()
	require.Equal(t, "gardener: Seamless runs no chat model, so a request in words is not read: "+
		"file the change as exact operations (merge, archive, reproject, rekind, consolidate, split) with gardener_propose", msg)
	for _, op := range OpNames {
		require.Contains(t, msg, op)
	}
}
