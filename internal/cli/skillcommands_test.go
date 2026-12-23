package cli_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
	"github.com/abanna/herdr-agentisan/skills"
)

// Check inline examples under known command groups, except the two named as unavailable.
func TestSkillNamesOnlyRealCommands(t *testing.T) {
	t.Parallel()
	groups := map[string]bool{}
	for _, c := range cli.Root().Commands() {
		groups[c.Name()] = true
	}
	flag := regexp.MustCompile(`--([a-z][a-z-]*)`)
	seen := 0
	for _, path := range []string{"SKILL.md", "references/boss-loop.md", "references/messaging.md"} {
		raw, err := skills.FS.ReadFile("herdr-workforce/" + path)
		require.NoError(t, err)
		page := regexp.MustCompile("(?s)```.*?```").ReplaceAllString(string(raw), "")
		for _, m := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(page, -1) {
			code := strings.TrimPrefix(strings.Join(strings.Fields(m[1]), " "), "herdr-agentisan ")
			words := strings.Fields(code)
			if len(words) < 2 || !groups[words[0]] || code == "boss handoff" || code == "worker spawn --replaces" {
				continue
			}
			found, _, err := cli.Root().Find(words)
			require.NoError(t, err, "%s: %s", path, code)
			assert.False(t, found.HasSubCommands(), "%s: no such command: %s", path, code)
			for _, f := range flag.FindAllStringSubmatch(code, -1) {
				assert.True(t, f[1] == "help" || found.Flag(f[1]) != nil, "%s: %s has no --%s", path, code, f[1])
			}
			seen++
		}
	}
	assert.Greater(t, seen, 20, "the pages were read")
	ref, err := skills.FS.ReadFile("herdr-workforce/references/messaging.md")
	require.NoError(t, err)
	_, body, _ := strings.Cut(string(ref), "\n## Body\n")
	body, _, _ = strings.Cut(body, "\n## ")
	check := func(name, section string, terms ...string) {
		t.Run(name, func(t *testing.T) {
			for _, term := range terms {
				assert.Contains(t, strings.Join(strings.Fields(section), " "), term)
			}
		})
	}
	check("dashboard", skillSection(t, "## Run a command"), "dashboard above you", "dashboard_error")
	check("warnings", skillSection(t, "## Read the result"), "data.warnings", "same saved ID")
	check("levels", skillSection(t, "## Context notices (D7)"), "token ceiling", "worker ctx", "not_a_worker", "data.boss[].ctx")
	check("orders", skillSection(t, "## Message a worker or a boss"), "--message-id <id> -- <to>", "--message-id <id> --file <path> -- <to>")
	check("file", body, "non-orders", "send <to> --file", "every order", "after `too_large`", "saved ID",
		"--message-id <id> --file <path> -- <to>", "absolute path", "byte count", "SHA-256", "unchanged")
}
