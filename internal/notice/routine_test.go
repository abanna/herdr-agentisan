package notice_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/abanna/herdr-agentisan/internal/notice"
)

func TestRoutineKinds(t *testing.T) {
	t.Parallel()
	all := []string{"approved", "ci_passed"}
	assert.True(t, notice.ValidSkip(all))
	assert.True(t, notice.ValidSkip([]string{}))
	assert.False(t, notice.Routine([]string{"ci_passed"}, "approved", "thumbs up"))
	assert.False(t, notice.Routine([]string{"approved"}, "ci_passed", "CI passed"))
	assert.False(t, notice.ValidSkip([]string{"approved", "approved"}))
	for _, k := range append([]notice.Kind{"future", "notices", "post", "undelivered", "returned", ""}, notice.Kinds...) {
		want := k == notice.Approved || k == notice.CIPassed
		assert.Equal(t, want, notice.ValidSkip([]string{string(k)}), k)
		assert.Equal(t, want, notice.Routine(all, string(k), "done"), k)
		assert.False(t, notice.Routine(nil, string(k), "done"), k)
		assert.False(t, notice.Routine(all, string(k), "(part 2 of 2) done"), k)
	}
}
