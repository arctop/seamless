package dialogtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBounds(t *testing.T) {
	stopAt := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	t.Run("reach ends it as a deadline does", func(t *testing.T) {
		var b Bounds
		ctx, cancel := b.Bound(context.Background(), stopAt)
		defer cancel()
		dl, ok := ctx.Deadline()
		require.True(t, ok)
		require.Equal(t, stopAt, dl)
		require.NoError(t, ctx.Err())
		child, stop := context.WithCancel(ctx)
		defer stop()
		b.Reach()
		<-ctx.Done()
		<-child.Done()
		require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
		require.ErrorIs(t, child.Err(), context.DeadlineExceeded)
		cancel()
		require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded, "the first end stands")
	})

	t.Run("reach ends only the dialogs waiting then", func(t *testing.T) {
		var b Bounds
		first, cancel1 := b.Bound(context.Background(), stopAt)
		defer cancel1()
		b.Reach()
		second, cancel2 := b.Bound(context.Background(), stopAt)
		defer cancel2()
		require.ErrorIs(t, first.Err(), context.DeadlineExceeded)
		require.NoError(t, second.Err())
	})

	t.Run("the call's end and the dialog's cancel end it", func(t *testing.T) {
		var b Bounds
		parent, end := context.WithCancel(context.WithValue(context.Background(), keyT{}, "v"))
		ctx, cancel := b.Bound(parent, stopAt)
		defer cancel()
		require.Equal(t, "v", ctx.Value(keyT{}), "the call's values")
		end()
		<-ctx.Done()
		require.ErrorIs(t, ctx.Err(), context.Canceled)

		ctx, cancel = b.Bound(context.Background(), stopAt)
		cancel()
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		b.Reach()
		require.ErrorIs(t, ctx.Err(), context.Canceled)
	})
}

type keyT struct{}
