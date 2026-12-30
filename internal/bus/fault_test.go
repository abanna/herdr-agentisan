//go:build linux

package bus_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abanna/herdr-agentisan/internal/bus"
	"github.com/stretchr/testify/require"
)

// Link the process's actual descriptors to the entries in its network namespace.
func TestNoListener(t *testing.T) {
	b, err := bus.Open(t.Context(), bus.Config{Dir: t.TempDir(), Stream: "X", Filter: "x.*", Durable: "x"})
	require.NoError(t, err)
	defer b.Close()
	entries, err := os.ReadDir("/proc/self/fd")
	require.NoError(t, err)
	ours := map[string]bool{}
	for _, entry := range entries {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", entry.Name()))
		if os.IsNotExist(err) {
			continue
		}
		require.NoError(t, err)
		if strings.HasPrefix(target, "socket:[") {
			ours[strings.TrimSuffix(strings.TrimPrefix(target, "socket:["), "]")] = true
		}
	}
	for _, name := range []string{"tcp", "tcp6", "udp", "udp6"} {
		data, err := os.ReadFile("/proc/self/net/" + name)
		if os.IsNotExist(err) && strings.HasSuffix(name, "6") {
			continue
		}
		require.NoError(t, err)
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n")[1:] {
			fields := strings.Fields(line)
			require.Greater(t, len(fields), 9)
			if fields[3] == "0A" || strings.HasPrefix(name, "udp") {
				require.False(t, ours[fields[9]], line)
			}
		}
	}
}

func TestDuplicateWindow(t *testing.T) {
	ctx := t.Context()
	cfg := bus.Config{Dir: t.TempDir(), Stream: "TEST", Filter: "work.*", Durable: "reader", Window: 300 * time.Millisecond}
	if os.Getenv("TEST_REAL_WINDOW") == "1" {
		cfg.Window = 2 * time.Minute
	}
	b, err := bus.Open(ctx, cfg)
	require.NoError(t, err)
	defer b.Close()
	var events []bus.Event
	for i := range 20 {
		e := bus.Event{ID: fmt.Sprint(i), Subject: "work.x"}
		first, err := b.Publish(ctx, e)
		require.NoError(t, err)
		require.False(t, first.Duplicate)
		again, err := b.Publish(ctx, e)
		require.NoError(t, err)
		require.True(t, again.Duplicate)
		require.Equal(t, first.Sequence, again.Sequence)
		events = append(events, e)
	}
	time.Sleep(cfg.Window + time.Second)
	for i, e := range events {
		again, err := b.Publish(ctx, e)
		require.NoError(t, err)
		require.False(t, again.Duplicate)
		require.EqualValues(t, 21+i, again.Sequence)
	}
	var read []string
	for range 2 * len(events) {
		require.NoError(t, b.Receive(ctx, func(_ context.Context, e bus.Event) (bus.Result, error) {
			read = append(read, e.ID)
			return bus.Done, nil
		}, func(context.Context, string, uint64) error { t.Fatal("failed"); return nil }))
	}
	require.Equal(t, read[:20], read[20:])
}
