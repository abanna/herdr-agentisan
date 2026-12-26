package bossshift_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/bossshift"
)

func TestReadInFormat(t *testing.T) {
	t.Parallel()
	r := bossshift.ReadIn{
		Project: "app", Attempt: "a1", Rules: readInFile(t, core),
		Progress: readInFile(t, note+"\n"+strings.Repeat("\xff", 50000)),
	}
	const state = "state ·\n"
	const rules, progress = "Rules:\n" + core, "Progress (handoff claim):\n" + note + "\n"
	body := state + rules + progress
	footer := fmt.Sprintf("Bytes: state=%d rules=%d progress=%d total=%%05d\n", len(state), len(rules), len(progress))
	want := body + fmt.Sprintf(footer, len(body)+len(fmt.Sprintf(footer, 0)))
	got, err := r.Format("app", state)
	require.NoError(t, err)
	require.Equal(t, want, got)
	for _, id := range []string{"", "../id", "a\nb", strings.Repeat("x", 81)} {
		bad := bossshift.ReadIn{Project: "app", Attempt: id}
		got, err = bad.Format("app", state)
		require.ErrorContains(t, err, "attempt")
		require.Empty(t, got)
	}
	got, err = r.Format("other", state)
	require.ErrorContains(t, err, "team")
	require.Empty(t, got)
}

func TestReadInByteLimit(t *testing.T) {
	t.Parallel()
	r := bossshift.ReadIn{Project: "app", Attempt: "a1"}
	state := strings.Repeat("界", 7000) + "\n"
	base, err := r.Format("app", state)
	require.NoError(t, err)
	for _, n := range []int{24999, 25000, 25001} {
		got, err := r.Format("app", state+strings.Repeat("x", n-len(base)))
		if n > 25000 {
			require.ErrorContains(t, err, "25000")
			require.Empty(t, got)
			continue
		}
		require.NoError(t, err)
		require.Len(t, got, n)
		require.True(t, strings.HasSuffix(got, fmt.Sprintf("total=%d\n", n)))
	}
}

func TestReadInShortAtLimit(t *testing.T) {
	t.Parallel()
	r := bossshift.ReadIn{Project: "app", Attempt: "a1"}
	// A full digest at the byte limit survives intact. One byte more
	// switches to the short digest, including its own smaller footer.
	short := "short\n"
	r.Short, r.ShortLimit = short, 284
	state := strings.Repeat("界", 7000)
	out, err := r.Format("app", state)
	require.NoError(t, err)
	state += strings.Repeat("x", 24999-len(out)) + "\n"
	out, err = r.Format("app", state)
	require.NoError(t, err)
	require.Len(t, out, 25000)
	require.True(t, strings.HasPrefix(out, state))
	full := out
	out, err = r.Format("app", state+"x")
	require.NoError(t, err)
	require.Equal(t, short+"Rules: missing (not configured)\nProgress: missing (not configured)\n"+
		fmt.Sprintf("Bytes: state=6 rules=32 progress=35 total=%05d\n", len(out)), out)

	// The same 25,000 bytes must also be accepted on the fallback path.
	r.Short, r.ShortLimit = state, len(state)
	out, err = r.Format("app", state+"x")
	require.NoError(t, err)
	require.Equal(t, full, out)
}
