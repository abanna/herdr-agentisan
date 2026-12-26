package workforce_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

func TestSuggestionUsesLowWeekUntilReset(t *testing.T) {
	t.Parallel()
	now := time.Unix(4000000000, 0)
	week := func(used int, age time.Duration) snapshot.Week {
		return snapshot.Week{
			Limit:      snapshot.Limit{Used: used, ResetsAt: now.Add(time.Hour)},
			ReportedAt: now.Add(-age),
		}
	}
	reset := week(95, time.Second)
	reset.ResetsAt = now
	fresh := week(94, 179*time.Second)
	low := week(95, time.Second)
	for _, tc := range []struct {
		name            string
		claude, codex   snapshot.Week
		reading, reason string
	}{
		{"94 percent used", fresh, fresh, "Claude 6% (179s ago)", "Suggest Claude next because it has fewer workers"},
		{"95 percent used", low, fresh, "Claude 5% (1s ago)", "Suggest Codex next because Claude has 5% or less left"},
		{"exhausted", week(100, 0), fresh, "Claude 0% (0s ago)", "Suggest Codex next"},
		{"stale low", week(95, 180*time.Second), fresh, "Claude 5% (stale, 180s ago)", "Suggest Codex next because Claude has 5% or less left"},
		{"stale alternative", low, week(1, 180*time.Second), "Codex 99% (stale, 180s ago)", "Suggest Codex next because Claude has 5% or less left"},
		{"stale room", week(94, 180*time.Second), fresh, "Claude 6% (stale, 180s ago)", "Use counts only"},
		{"both low equal", low, low, "Both limits are low", "Suggest Claude next because it has fewer workers"},
		{"Codex has more", week(100, 0), week(96, 0), "Both limits are low", "Suggest Codex next because it has more left"},
		{"Claude has more", low, week(100, time.Hour), "Both limits are low", "Suggest Claude next because it has more left"},
		{"reset", reset, fresh, "Claude unknown", "Suggest Claude next"},
		{"future", week(95, -time.Second), fresh, "Claude unknown", "Suggest Claude next"},
		{"invalid", week(101, 0), fresh, "Claude unknown", "Suggest Claude next"},
		{"missing alternative", low, snapshot.Week{}, "Codex unknown", "Suggest Codex next because Claude has 5% or less left"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, mixedConfig)
			f.h.addTab(f.ws, "ha-qa-1", "codex", "working")
			f.svc.Now = func() time.Time { return now }
			f.svc.Weekly = func() map[string]snapshot.Week {
				weeks := map[string]snapshot.Week{"claude": tc.claude}
				if !tc.codex.ReportedAt.IsZero() {
					weeks["codex"] = tc.codex
				}
				return weeks
			}
			got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
			require.NoError(t, err)
			require.Contains(t, got.ProviderAdvice, tc.reading)
			require.Contains(t, got.ProviderAdvice, tc.reason)
		})
	}
}
