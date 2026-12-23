package daemon_test

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/skills"
)

// TestSkillClassifiesEveryWorkforceCode: the shipped skill's "Read the
// result" names every code of the workforce ops' table, and every op-level
// and CLI code, as a refusal (the team unchanged) or an unknown outcome (#219), so
// a code the daemon gains fails it; each command's refusal list, with what
// it inherits, is exactly the permitted set below, the hand-kept derivation
// of the codes the binary answers before anything in the team changes
// (Addendum 3; Addendum 7 for the Jev call before some of spawn's).
func TestSkillClassifiesEveryWorkforceCode(t *testing.T) {
	t.Parallel()
	page, err := skills.FS.ReadFile("herdr-workforce/SKILL.md")
	require.NoError(t, err)
	_, section, ok := strings.Cut(string(page), "\n## Read the result\n")
	require.True(t, ok, "SKILL.md has no Read the result")
	section, _, _ = strings.Cut(section, "\n## ")
	var codesIn func(start string) map[string]bool
	codesIn = func(start string) map[string]bool {
		_, rest, _ := strings.Cut(section, start)
		rest, _, _ = strings.Cut(rest, "\n\n")
		rest, _, _ = strings.Cut(rest, "\n- ")
		in := map[string]bool{}
		for _, m := range regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(rest, -1) {
			in[m[1]] = true
		}
		for _, m := range regexp.MustCompile("those of `([a-z ]+)`").FindAllStringSubmatch(rest, -1) {
			maps.Copy(in, codesIn("\n- `"+m[1]+"`:"))
		}
		return in
	}
	every := []string{"daemon_unavailable", "unknown_op", "unsupported_version"}
	upCodes := []string{"unknown_project", "config_invalid", "bypasses_agentisan", "preflight_failed", "invalid_id", "unknown_role", "override_refused", "routing_blocked", "provider_mismatch"}
	permitted := map[string][]string{
		"team up":        upCodes,
		"worker spawn":   append(slices.Clone(upCodes), "unknown_group", "slot_cap", "provider_refused"),
		"worker retire":  {"bad_request", "config_invalid", "bypasses_agentisan", "unknown_worker", "not_a_worker", "handoff_timeout"},
		"message status": {"message_unavailable", "bad_request", "caller_unverified", "unknown_sender", "herdr_failed", "herdr_gone", "config_invalid", "bypasses_agentisan"},
		"send":           {"message_id_conflict", "bad_request", "too_large", "caller_unverified", "unknown_sender", "unknown_recipient", "herdr_failed", "herdr_gone", "config_invalid", "bypasses_agentisan"},
	}
	codes := []string{"bad_request", "unknown_op", "unsupported_version", "not_ready", "timeout", "failed", "daemon_unavailable", "daemon_no_answer", "caller_unverified", "too_large", "herdr_failed", "herdr_gone"}
	for _, row := range daemon.WorkforceCodeRows() {
		codes = append(codes, row.Code)
	}
	classified := codesIn("Every other code is an unknown outcome")
	for command, refusals := range permitted {
		refused := codesIn("\n- `" + command + "`:")
		maps.Copy(refused, codesIn("\n- every command:"))
		maps.Copy(classified, refused)
		assert.ElementsMatch(t, append(slices.Clone(every), refusals...), slices.Collect(maps.Keys(refused)), "%s's refusals", command)
		assert.Subset(t, codes, refusals, "%s: a refusal the binary does not answer", command)
	}
	for _, code := range codes {
		assert.True(t, classified[code], "%s is neither a refusal nor an unknown outcome", code)
	}
}
