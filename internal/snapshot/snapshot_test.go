package snapshot_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

const valid = `{
  "v": 1,
  "at": "2026-10-09T17:19:00Z",
  "team": "agentisan",
  "project": {"color": "#bd93f9", "prs": [
    {"number": 878, "ci": "pending", "codex": "pending", "merge": "blocked"},
    {"number": 886, "ci": "success", "codex": "approved", "merge": "clean"}
  ], "issues": 14, "slots": {"used": 1, "total": 2}},
  "boss": {"name": "boss", "pane_id": "w1:p1", "status": "working", "agent": "claude", "model": "opus", "ctx": 23, "item": "#867 release", "stage": "review",
           "stage_started_at": "2026-10-09T17:07:00Z", "watchers": 4, "started_at": "2026-10-09T15:05:00Z"},
  "groups": [
    {"name": "coders", "description": "write code", "agents": [
      {"name": "pee01", "pane_id": "w2:p1", "status": "working", "agent": "claude", "model": "claude-opus-4-1", "ctx": 38, "item": "r2", "stage": "J1 re-run", "stage_started_at": "2026-10-09T17:12:30Z"},
      {"name": "pee02", "pane_id": "w2:p2", "status": "idle", "model": "opus"}
    ]},
    {"name": "qa", "agents": []}
  ]
}`

// FileSource is what the dashboard polls; this fails to compile if it ever
// stops satisfying the interface.
var _ snapshot.Source = snapshot.FileSource{}

func TestDecodeReadsTheContract(t *testing.T) {
	t.Parallel()

	got, err := snapshot.Decode(strings.NewReader(valid))
	require.NoError(t, err)

	utc := func(h, m, sec int) *time.Time { return new(time.Date(2026, 10, 9, h, m, sec, 0, time.UTC)) }
	want := snapshot.Snapshot{
		V:    snapshot.Version,
		At:   time.Date(2026, 10, 9, 17, 19, 0, 0, time.UTC),
		Team: "agentisan",
		Project: &snapshot.Project{
			Color: "#bd93f9",
			PRs: []snapshot.PR{
				{Number: 878, CI: snapshot.CIPending, Codex: snapshot.CodexPending, Merge: snapshot.MergeBlocked},
				{Number: 886, CI: snapshot.CISuccess, Codex: snapshot.CodexApproved, Merge: snapshot.MergeClean},
			},
			Issues: new(14),
			Slots:  &snapshot.Slots{Used: 1, Total: 2},
		},
		Boss: &snapshot.Boss{
			Agent: snapshot.Agent{
				Name: "boss", PaneID: "w1:p1", Status: snapshot.StatusWorking, Kind: "claude", Model: "opus",
				Ctx: new(23), Item: "#867 release", Stage: "review", StageStartedAt: utc(17, 7, 0),
			},
			Watchers:  new(4),
			StartedAt: utc(15, 5, 0),
		},
		Groups: []snapshot.Group{
			{Name: "coders", Description: "write code", Agents: []snapshot.Agent{
				{Name: "pee01", PaneID: "w2:p1", Status: snapshot.StatusWorking, Kind: "claude", Model: "claude-opus-4-1", Ctx: new(38), Item: "r2", Stage: "J1 re-run", StageStartedAt: utc(17, 12, 30)},
				{Name: "pee02", PaneID: "w2:p2", Status: snapshot.StatusIdle, Model: "opus"},
			}},
			{Name: "qa", Agents: []snapshot.Agent{}},
		},
	}
	assert.True(t, want.At.Equal(got.At))
	got.At = want.At
	assert.Equal(t, want, got)
}

// TestDecodeAcceptsEveryContractValue walks the edges the contract allows: each
// status, ctx at both ends of its range, a missing ctx and a snapshot with no
// boss and no groups.
func TestDecodeAcceptsEveryContractValue(t *testing.T) {
	t.Parallel()

	agent := func(fields string) string {
		return `{"v":1,"team":"t","groups":[{"name":"g","agents":[{"name":"a","pane_id":"w1:p1","model":"opus",` + fields + `}]}]}`
	}
	project := func(fields string) string { return `{"v":1,"team":"t","project":{` + fields + `}}` }
	pr := func(field string) string { return project(`"prs":[` + prWith(field) + `]`) }
	boss := func(fields string) string {
		return `{"v":1,"team":"t","boss":{"name":"boss","status":"working",` + fields + `}}`
	}
	tests := map[string]string{
		"working":         agent(`"status":"working"`),
		"idle":            agent(`"status":"idle"`),
		"blocked":         agent(`"status":"blocked"`),
		"done":            agent(`"status":"done"`),
		"ready":           agent(`"status":"ready"`),
		"unknown":         agent(`"status":"unknown"`),
		"ctx 0":           agent(`"status":"idle","ctx":0`),
		"ctx 100":         agent(`"status":"idle","ctx":100`),
		"ctx missing":     agent(`"status":"idle"`),
		"no boss, groups": `{"v":1,"team":"t","groups":[]}`,
		"groups omitted":  `{"v":1,"team":"t"}`,
		// JSON whitespace includes CR: a writer on another platform frames
		// the same document.
		"CRLF framing and a final CRLF": "{\"v\":1,\r\n\"team\":\"t\",\r\n\"groups\":[]}\r\n",
		"a final newline":               "{\"v\":1,\"team\":\"t\",\"groups\":[]}\n",
		"many small agents":             manyAgents(2000),
		"exactly MaxBytes":              padTo(`{"v":1,"team":"t","groups":[]}`, snapshot.MaxBytes),
		// The optional fields of the project, the boss and each agent, at
		// every value their domains allow.
		"ci pending":                 pr(`"ci":"pending"`),
		"ci success":                 pr(`"ci":"success"`),
		"ci failure":                 pr(`"ci":"failure"`),
		"ci unknown":                 pr(`"ci":"unknown"`),
		"codex pending":              pr(`"codex":"pending"`),
		"codex approved":             pr(`"codex":"approved"`),
		"codex findings":             pr(`"codex":"findings"`),
		"codex unknown":              pr(`"codex":"unknown"`),
		"merge clean":                pr(`"merge":"clean"`),
		"merge blocked":              pr(`"merge":"blocked"`),
		"merge behind":               pr(`"merge":"behind"`),
		"merge dirty":                pr(`"merge":"dirty"`),
		"board unread":               project(`"board_unread":3`),
		"board unread 0":             project(`"board_unread":0`),
		"merge draft":                pr(`"merge":"draft"`),
		"merge unstable":             pr(`"merge":"unstable"`),
		"merge has_hooks":            pr(`"merge":"has_hooks"`),
		"merge unknown":              pr(`"merge":"unknown"`),
		"pr number 1":                pr(`"number":1`),
		"an empty project":           project(``),
		"no open PRs":                project(`"prs":[]`),
		"PRs not reported":           project(`"prs":null`),
		"issues 0":                   project(`"issues":0`),
		"slots 0 of 0":               project(`"slots":{"used":0,"total":0}`),
		"slots all used":             project(`"slots":{"used":3,"total":3}`),
		"slots, one held":            project(`"slots":{"used":1,"total":3,"held":1}`),
		"slots all held":             project(`"slots":{"used":0,"total":2,"held":2}`),
		"slots, none held":           project(`"slots":{"used":1,"total":2,"held":0}`),
		"a lower-case colour":        project(`"color":"#bd93f9"`),
		"an upper-case colour":       project(`"color":"#BD93F9"`),
		"watchers 0":                 boss(`"watchers":0`),
		"a boss start time":          boss(`"started_at":"2026-10-09T15:05:00Z"`),
		"a boss stage start time":    boss(`"stage_started_at":"2026-10-09T15:05:00Z"`),
		"a stage start time":         agent(`"status":"idle","stage_started_at":"2026-10-09T17:12:30Z"`),
		"a time with an offset":      agent(`"status":"idle","stage_started_at":"2026-10-09T17:12:30+05:30"`),
		"a time with -00:00":         agent(`"status":"idle","stage_started_at":"2026-10-09T17:12:30-00:00"`),
		"a time with a fraction":     agent(`"status":"idle","stage_started_at":"2026-10-09T17:12:30.123456789Z"`),
		"the first RFC 3339 instant": agent(`"status":"idle","stage_started_at":"0000-01-01T00:00:00Z"`),
		"the last RFC 3339 instant":  agent(`"status":"idle","stage_started_at":"9999-12-31T23:59:59.999999999Z"`),
		"a null stage start time":    agent(`"status":"idle","stage_started_at":null`),
		"a fraction of 30 digits":    agent(`"status":"idle","stage_started_at":"2026-10-09T17:12:30.123456789012345678901234567890Z"`),
		"many PRs":                   manyPRs(500),
		// unnamed marks a row herdr knows by no agent name (ADR-001 A18):
		// absent and false both mean Name is an agent name.
		"an unnamed agent": agent(`"status":"unknown","unnamed":true`),
		"unnamed false":    agent(`"status":"idle","unnamed":false`),
		"an unnamed boss":  boss(`"unnamed":true`),
		// shell marks a pane no agent runs in (ADR-001 A38): absent and
		// false both mean an agent row, and a shell is always unnamed.
		"a shell":                 agent(`"status":"unknown","unnamed":true,"shell":true`),
		"a shell with a handoff":  agent(`"status":"ready","unnamed":true,"shell":true`),
		"shell false":             agent(`"status":"idle","shell":false`),
		"a boss with shell false": boss(`"shell":false`),
		// tab_id and idle_since are optional (ADR-001 A37): absent, empty
		// and null all mean not reported.
		"a tab id":                       agent(`"status":"idle","tab_id":"w2:t1"`),
		"an empty tab id":                agent(`"status":"idle","tab_id":""`),
		"an idle start":                  agent(`"status":"idle","idle_since":"2026-10-09T17:12:30Z"`),
		"an idle start offset":           agent(`"status":"done","idle_since":"2026-10-09T17:12:30+05:30"`),
		"a null idle start":              agent(`"status":"idle","idle_since":null`),
		"a boss's tab and rest":          boss(`"tab_id":"w1:t1","idle_since":"2026-10-09T17:12:30Z"`),
		"the first instant at rest":      agent(`"status":"idle","idle_since":"0000-01-01T00:00:00Z"`),
		"the last instant at rest":       agent(`"status":"idle","idle_since":"9999-12-31T23:59:59.999999999Z"`),
		"a rest with 30 fraction digits": agent(`"status":"idle","idle_since":"2026-10-09T17:12:30.123456789012345678901234567890Z"`),
		// stage_at and stage_stale are optional (ADR-001 A42): absent, null
		// and false all mean not reported, a current stage.
		"a stage_at":                   agent(`"status":"idle","stage":"x","stage_at":"2026-10-09T17:12:30Z"`),
		"a null stage_at":              agent(`"status":"idle","stage":"x","stage_at":null`),
		"a stale stage":                agent(`"status":"idle","stage":"x","stage_at":"2026-10-09T17:12:30Z","stage_stale":true`),
		"a stale stage of unknown age": agent(`"status":"unknown","stage":"x","stage_stale":true`),
		"stage_stale false":            agent(`"status":"idle","stage":"x","stage_stale":false`),
		"a boss's stale stage":         boss(`"stage":"x","stage_at":"2026-10-09T17:12:30+05:30","stage_stale":true`),
		"no model":                     `{"v":1,"team":"t","groups":[{"name":"g","agents":[{"name":"a","pane_id":"w1:p1","status":"idle"}]}]}`,
		// agent is optional and open (ADR-001 A68): whatever herdr detects,
		// a kind this build has never heard of included; absent, empty and
		// null all mean not reported, the only agent a shell may carry.
		"a claude":                      agent(`"status":"working","agent":"claude"`),
		"a codex":                       agent(`"status":"working","agent":"codex"`),
		"an agent herdr adds":           agent(`"status":"idle","agent":"gemini"`),
		"an agent wider than a column":  agent(`"status":"idle","agent":"opencode-nightly"`),
		"an agent with no model":        `{"v":1,"team":"t","groups":[{"name":"g","agents":[{"name":"a","pane_id":"w1:p1","status":"unknown","agent":"codex"}]}]}`,
		"an empty agent":                agent(`"status":"idle","agent":""`),
		"a null agent":                  agent(`"status":"idle","agent":null`),
		"a boss's agent":                boss(`"agent":"codex"`),
		"a shell with an empty agent":   agent(`"status":"unknown","unnamed":true,"shell":true,"agent":""`),
		"an agent in another case":      agent(`"status":"idle","agent":"Codex"`),
		"an agent in a CRLF-framed row": "{\"v\":1,\"team\":\"t\",\"groups\":[{\"name\":\"g\",\"agents\":[{\"name\":\"a\",\"status\":\"idle\",\r\n\"agent\":\"codex\"}]}]}\r\n",
		"an empty team name":            `{"v":1,"team":"","groups":[]}`,
		"an empty agent list":           `{"v":1,"team":"t","groups":[{"name":"g","agents":[]}]}`,
	}
	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := snapshot.Decode(strings.NewReader(in))
			require.NoError(t, err)
		})
	}
}

// TestDecodeRefuses: the contract is strict. A version this build does not
// speak is ErrUnsupportedVersion, even when it carries fields v1 lacks, and
// everything else that breaks the contract is ErrInvalid.
func TestDecodeRefuses(t *testing.T) {
	t.Parallel()

	agent := func(fields string) string {
		return `{"v":1,"team":"t","groups":[{"name":"g","agents":[{` + fields + `}]}]}`
	}
	project := func(fields string) string { return `{"v":1,"team":"t","project":{` + fields + `}}` }
	pr := func(field string) string { return project(`"prs":[` + prWith(field) + `]`) }
	boss := func(fields string) string {
		return `{"v":1,"team":"t","boss":{"name":"boss","status":"working",` + fields + `}}`
	}
	tests := map[string]struct {
		in       string
		want     error
		contains []string // the error names what broke the contract
	}{
		"v missing":                        {in: `{"team":"t","groups":[]}`, want: snapshot.ErrUnsupportedVersion},
		"v 0":                              {in: `{"v":0,"team":"t","groups":[]}`, want: snapshot.ErrUnsupportedVersion},
		"v 2":                              {in: `{"v":2,"team":"t","groups":[]}`, want: snapshot.ErrUnsupportedVersion},
		"v 2 with a field v1 lacks":        {in: `{"v":2,"team":"t","groups":[],"projects":[]}`, want: snapshot.ErrUnsupportedVersion},
		"v is a string":                    {in: `{"v":"1","team":"t","groups":[]}`, want: snapshot.ErrInvalid},
		"unknown top-level field":          {in: `{"v":1,"team":"t","groups":[],"extra":1}`, want: snapshot.ErrInvalid},
		"unknown agent field":              {in: agent(`"name":"a","status":"idle","colour":"red"`), want: snapshot.ErrInvalid},
		"unknown status":                   {in: agent(`"name":"a","status":"asleep"`), want: snapshot.ErrInvalid},
		"empty status":                     {in: agent(`"name":"a","status":""`), want: snapshot.ErrInvalid},
		"status missing":                   {in: agent(`"name":"a"`), want: snapshot.ErrInvalid},
		"ctx -1":                           {in: agent(`"name":"a","status":"idle","ctx":-1`), want: snapshot.ErrInvalid},
		"ctx 101":                          {in: agent(`"name":"a","status":"idle","ctx":101`), want: snapshot.ErrInvalid},
		"ctx fractional":                   {in: agent(`"name":"a","status":"idle","ctx":42.5`), want: snapshot.ErrInvalid},
		"empty agent name":                 {in: agent(`"name":"","status":"idle"`), want: snapshot.ErrInvalid},
		"agent name missing":               {in: agent(`"status":"idle"`), want: snapshot.ErrInvalid},
		"boss with an empty name":          {in: `{"v":1,"team":"t","boss":{"name":"","status":"idle"},"groups":[]}`, want: snapshot.ErrInvalid},
		"boss ctx out of range":            {in: `{"v":1,"team":"t","boss":{"name":"boss","status":"idle","ctx":140},"groups":[]}`, want: snapshot.ErrInvalid},
		"boss with an unknown status":      {in: `{"v":1,"team":"t","boss":{"name":"boss","status":"zzz"},"groups":[]}`, want: snapshot.ErrInvalid},
		"empty group name":                 {in: `{"v":1,"team":"t","groups":[{"name":"","agents":[]}]}`, want: snapshot.ErrInvalid},
		"not JSON":                         {in: `not json`, want: snapshot.ErrInvalid},
		"empty input":                      {in: ``, want: snapshot.ErrInvalid},
		"an empty object":                  {in: `{}`, want: snapshot.ErrUnsupportedVersion},
		"an array, not an object":          {in: `[1]`, want: snapshot.ErrInvalid},
		"trailing data":                    {in: `{"v":1,"team":"t","groups":[]} {"v":1}`, want: snapshot.ErrInvalid},
		"trailing closing brace":           {in: `{"v":1,"team":"t","groups":[]}}`, want: snapshot.ErrInvalid},
		"larger than the snapshot ceiling": {in: `{"v":1,"team":"` + strings.Repeat("x", snapshot.MaxBytes) + `","groups":[]}`, want: snapshot.ErrInvalid},
		"one byte past MaxBytes":           {in: padTo(`{"v":1,"team":"t","groups":[]}`, snapshot.MaxBytes+1), want: snapshot.ErrInvalid, contains: []string{"larger than"}},
		// encoding/json matches keys case-insensitively and keeps the last of
		// a duplicate; the contract is exact about both.
		"v in another case":            {in: `{"V":1,"team":"t","groups":[]}`, want: snapshot.ErrInvalid, contains: []string{`"V"`}},
		"a key in another case":        {in: `{"v":1,"TEAM":"t","groups":[]}`, want: snapshot.ErrInvalid, contains: []string{`"TEAM"`}},
		"an agent key in another case": {in: agent(`"name":"a","Status":"idle"`), want: snapshot.ErrInvalid, contains: []string{`"Status"`}},
		"a duplicate key":              {in: `{"v":1,"team":"a","team":"b","groups":[]}`, want: snapshot.ErrInvalid, contains: []string{`"team"`, "twice"}},
		"a duplicate v":                {in: `{"v":1,"v":1,"team":"t","groups":[]}`, want: snapshot.ErrInvalid, contains: []string{`"v"`, "twice"}},
		"a duplicate agent key":        {in: agent(`"name":"a","status":"idle","name":"b"`), want: snapshot.ErrInvalid, contains: []string{`"name"`, "twice"}},
		"status in another case":       {in: agent(`"name":"a","status":"Idle"`), want: snapshot.ErrInvalid, contains: []string{`"Idle"`}},
		"unnamed is not a bool":        {in: agent(`"name":"a","status":"idle","unnamed":"yes"`), want: snapshot.ErrInvalid},
		"unnamed in another case":      {in: agent(`"name":"a","status":"idle","Unnamed":true`), want: snapshot.ErrInvalid, contains: []string{`"Unnamed"`}},
		"a named shell":                {in: agent(`"name":"a","status":"unknown","shell":true`), want: snapshot.ErrInvalid, contains: []string{`"a"`, "shell"}},
		"a shell for the boss":         {in: boss(`"unnamed":true,"shell":true`), want: snapshot.ErrInvalid, contains: []string{"never the boss"}},
		"shell is not a bool":          {in: agent(`"name":"a","status":"idle","unnamed":true,"shell":1`), want: snapshot.ErrInvalid},
		"shell in another case":        {in: agent(`"name":"a","status":"idle","unnamed":true,"Shell":true`), want: snapshot.ErrInvalid, contains: []string{`"Shell"`}},
		"tab_id is not a string":       {in: agent(`"name":"a","status":"idle","tab_id":7`), want: snapshot.ErrInvalid},
		"tab_id is an object":          {in: agent(`"name":"a","status":"idle","tab_id":{"id":"w2:t1"}`), want: snapshot.ErrInvalid},
		"tab_id in another case":       {in: agent(`"name":"a","status":"idle","tabId":"w2:t1"`), want: snapshot.ErrInvalid, contains: []string{`"tabId"`}},
		"idle_since in another case":   {in: agent(`"name":"a","status":"idle","Idle_Since":"2026-10-09T17:12:30Z"`), want: snapshot.ErrInvalid, contains: []string{`"Idle_Since"`}},
		"a duplicate idle_since":       {in: agent(`"name":"a","status":"idle","idle_since":null,"idle_since":null`), want: snapshot.ErrInvalid, contains: []string{`"idle_since"`, "twice"}},
		"stage_stale is not a bool":    {in: agent(`"name":"a","status":"idle","stage_stale":"yes"`), want: snapshot.ErrInvalid},
		"stage_stale is a number":      {in: agent(`"name":"a","status":"idle","stage_stale":1`), want: snapshot.ErrInvalid},
		"stage_stale in another case":  {in: agent(`"name":"a","status":"idle","Stage_Stale":true`), want: snapshot.ErrInvalid, contains: []string{`"Stage_Stale"`}},
		"stage_at in another case":     {in: agent(`"name":"a","status":"idle","stageAt":"2026-10-09T17:12:30Z"`), want: snapshot.ErrInvalid, contains: []string{`"stageAt"`}},
		"a duplicate stage_at":         {in: agent(`"name":"a","status":"idle","stage_at":null,"stage_at":null`), want: snapshot.ErrInvalid, contains: []string{`"stage_at"`, "twice"}},
		// agent is a string (ADR-001 A68), spelled exactly, once; a shell
		// is a pane herdr detects no agent in, so it carries none.
		"agent is a number":     {in: agent(`"name":"a","status":"idle","agent":7`), want: snapshot.ErrInvalid},
		"agent is a bool":       {in: agent(`"name":"a","status":"idle","agent":true`), want: snapshot.ErrInvalid},
		"agent is an object":    {in: agent(`"name":"a","status":"idle","agent":{"kind":"codex"}`), want: snapshot.ErrInvalid},
		"agent is an array":     {in: agent(`"name":"a","status":"idle","agent":["codex"]`), want: snapshot.ErrInvalid},
		"agent in another case": {in: agent(`"name":"a","status":"idle","Agent":"codex"`), want: snapshot.ErrInvalid, contains: []string{`"Agent"`}},
		"a duplicate agent":     {in: agent(`"name":"a","status":"idle","agent":"claude","agent":"codex"`), want: snapshot.ErrInvalid, contains: []string{`"agent"`, "twice"}},
		"a shell with an agent": {in: agent(`"name":"w2:p4","status":"unknown","unnamed":true,"shell":true,"agent":"codex"`), want: snapshot.ErrInvalid, contains: []string{`"w2:p4"`, "shell", `"codex"`}},
		"a boss agent not text": {in: boss(`"agent":1`), want: snapshot.ErrInvalid},
		"a boss agent re-cased": {in: boss(`"AGENT":"codex"`), want: snapshot.ErrInvalid, contains: []string{`"AGENT"`}},
		"v negative":            {in: `{"v":-1}`, want: snapshot.ErrUnsupportedVersion},
		"v past int64":          {in: `{"v":99999999999999999999,"team":"t","groups":[]}`, want: snapshot.ErrInvalid},
		"v not an integer":      {in: `{"v":1.0,"team":"t","groups":[]}`, want: snapshot.ErrInvalid},
		"ctx past int64":        {in: agent(`"name":"a","status":"idle","ctx":1e30`), want: snapshot.ErrInvalid},
		"a byte-order mark":     {in: "\xef\xbb\xbf" + `{"v":1,"team":"t","groups":[]}`, want: snapshot.ErrInvalid},
		"a UTF-16 document":     {in: utf16le(`{"v":1,"team":"t","groups":[]}`), want: snapshot.ErrInvalid},
		"a raw NUL in a string": {in: "{\"v\":1,\"team\":\"t\x00\",\"groups\":[]}", want: snapshot.ErrInvalid},
		// encoding/json refuses nesting past 10,000 levels; the object itself
		// is one, so 9,999 arrays reach the limit and 10,000 pass it. Either
		// way the value is no team name.
		"nesting at the JSON depth limit": {in: nested(9999), want: snapshot.ErrInvalid},
		"nesting one level past it":       {in: nested(10000), want: snapshot.ErrInvalid, contains: []string{"depth"}},
		"the offending agent is named": {
			in:   `{"v":1,"team":"t","groups":[{"name":"coders","agents":[{"name":"pee07","status":"idle","ctx":180}]}]}`,
			want: snapshot.ErrInvalid, contains: []string{"coders", "pee07", "180"},
		},
		"the version is named": {in: `{"v":3}`, want: snapshot.ErrUnsupportedVersion, contains: []string{"v 3", "v1"}},

		// The project: closed enums, positive PR numbers, counts that are
		// never negative, slots that never exceed their total, #rrggbb.
		"pr number 0":                     {in: pr(`"number":0`), want: snapshot.ErrInvalid, contains: []string{"number 0"}},
		"pr number -1":                    {in: pr(`"number":-1`), want: snapshot.ErrInvalid},
		"pr number fractional":            {in: pr(`"number":1.5`), want: snapshot.ErrInvalid},
		"pr number past int64":            {in: pr(`"number":1e30`), want: snapshot.ErrInvalid},
		"pr number missing":               {in: project(`"prs":[{"ci":"success","codex":"approved","merge":"clean"}]`), want: snapshot.ErrInvalid},
		"a duplicate pr number":           {in: project(`"prs":[` + prWith(`"number":7`) + `,` + prWith(`"number":7`) + `]`), want: snapshot.ErrInvalid, contains: []string{"#7", "twice"}},
		"unknown ci":                      {in: pr(`"ci":"green"`), want: snapshot.ErrInvalid, contains: []string{`"green"`}},
		"ci in another case":              {in: pr(`"ci":"SUCCESS"`), want: snapshot.ErrInvalid},
		"empty ci":                        {in: pr(`"ci":""`), want: snapshot.ErrInvalid},
		"unknown codex":                   {in: pr(`"codex":"thumbs_up"`), want: snapshot.ErrInvalid},
		"codex in another case":           {in: pr(`"codex":"Approved"`), want: snapshot.ErrInvalid},
		"unknown merge":                   {in: pr(`"merge":"conflicting"`), want: snapshot.ErrInvalid},
		"merge in another case":           {in: pr(`"merge":"CLEAN"`), want: snapshot.ErrInvalid},
		"an unknown pr key":               {in: pr(`"branch":"x"`), want: snapshot.ErrInvalid, contains: []string{`"branch"`}},
		"a pr key in another case":        {in: project(`"prs":[{"Number":1,"ci":"success","codex":"approved","merge":"clean"}]`), want: snapshot.ErrInvalid, contains: []string{`"Number"`}},
		"a duplicate pr key":              {in: project(`"prs":[{"number":1,"number":2,"ci":"success","codex":"approved","merge":"clean"}]`), want: snapshot.ErrInvalid, contains: []string{"twice"}},
		"issues -1":                       {in: project(`"issues":-1`), want: snapshot.ErrInvalid, contains: []string{"issues -1"}},
		"board unread -1":                 {in: project(`"board_unread":-1`), want: snapshot.ErrInvalid, contains: []string{"board_unread -1"}},
		"board unread fractional":         {in: project(`"board_unread":1.5`), want: snapshot.ErrInvalid},
		"board unread, not a number":      {in: project(`"board_unread":"3"`), want: snapshot.ErrInvalid},
		"issues fractional":               {in: project(`"issues":1.5`), want: snapshot.ErrInvalid},
		"issues past int64":               {in: project(`"issues":1e30`), want: snapshot.ErrInvalid},
		"slots used -1":                   {in: project(`"slots":{"used":-1,"total":2}`), want: snapshot.ErrInvalid},
		"slots total -1":                  {in: project(`"slots":{"used":0,"total":-1}`), want: snapshot.ErrInvalid},
		"slots used past total":           {in: project(`"slots":{"used":3,"total":2}`), want: snapshot.ErrInvalid, contains: []string{"3/2"}},
		"slots without used":              {in: project(`"slots":{"total":2}`), want: snapshot.ErrInvalid, contains: []string{`"used"`}},
		"slots without total":             {in: project(`"slots":{"used":0}`), want: snapshot.ErrInvalid, contains: []string{`"total"`}},
		"an unknown slots key":            {in: project(`"slots":{"used":0,"total":2,"free":2}`), want: snapshot.ErrInvalid},
		"slots held -1":                   {in: project(`"slots":{"used":0,"total":2,"held":-1}`), want: snapshot.ErrInvalid},
		"slots used and held past total":  {in: project(`"slots":{"used":2,"total":3,"held":2}`), want: snapshot.ErrInvalid, contains: []string{"2/3", "2 held"}},
		"slots held past total":           {in: project(`"slots":{"used":0,"total":1,"held":2}`), want: snapshot.ErrInvalid},
		"held, not a number":              {in: project(`"slots":{"used":0,"total":2,"held":"1"}`), want: snapshot.ErrInvalid},
		"a duplicate slots key":           {in: project(`"slots":{"used":0,"used":1,"total":2}`), want: snapshot.ErrInvalid},
		"colour without #":                {in: project(`"color":"bd93f9"`), want: snapshot.ErrInvalid, contains: []string{"bd93f9"}},
		"colour of three digits":          {in: project(`"color":"#fff"`), want: snapshot.ErrInvalid},
		"colour with alpha":               {in: project(`"color":"#bd93f9ff"`), want: snapshot.ErrInvalid},
		"colour by name":                  {in: project(`"color":"purple"`), want: snapshot.ErrInvalid},
		"colour not hex":                  {in: project(`"color":"#gg0000"`), want: snapshot.ErrInvalid},
		"colour with an escape":           {in: project(`"color":"#bd93f9\u001b"`), want: snapshot.ErrInvalid},
		"an unknown project key":          {in: project(`"repo":"x"`), want: snapshot.ErrInvalid, contains: []string{`"repo"`}},
		"a project key in another case":   {in: project(`"Issues":1`), want: snapshot.ErrInvalid, contains: []string{`"Issues"`}},
		"a project that is not an object": {in: `{"v":1,"team":"t","project":[]}`, want: snapshot.ErrInvalid},

		// The boss alone reports watchers and a start time.
		"watchers -1":                 {in: boss(`"watchers":-1`), want: snapshot.ErrInvalid, contains: []string{"watchers -1"}},
		"watchers fractional":         {in: boss(`"watchers":0.5`), want: snapshot.ErrInvalid},
		"watchers past int64":         {in: boss(`"watchers":1e30`), want: snapshot.ErrInvalid},
		"watchers on a group agent":   {in: agent(`"name":"a","status":"idle","watchers":1`), want: snapshot.ErrInvalid, contains: []string{`"watchers"`}},
		"started_at on a group agent": {in: agent(`"name":"a","status":"idle","started_at":"2026-10-09T15:05:00Z"`), want: snapshot.ErrInvalid, contains: []string{`"started_at"`}},
		"a boss key in another case":  {in: boss(`"Watchers":1`), want: snapshot.ErrInvalid, contains: []string{`"Watchers"`}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := snapshot.Decode(strings.NewReader(tc.in))
			require.ErrorIs(t, err, tc.want)
			for _, s := range tc.contains {
				assert.ErrorContains(t, err, s)
			}
		})
	}
}

// manyAgents is a valid snapshot of n small agents in one group.
func manyAgents(n int) string {
	var b strings.Builder
	b.WriteString(`{"v":1,"team":"t","groups":[{"name":"g","agents":[`)
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"name":"a%d","status":"idle"}`, i)
	}
	b.WriteString(`]}]}`)
	return b.String()
}

// manyPRs is a valid snapshot whose project has n open PRs.
func manyPRs(n int) string {
	prs := make([]string, n)
	for i := range prs {
		prs[i] = prWith(fmt.Sprintf(`"number":%d`, i+1))
	}
	return `{"v":1,"team":"t","project":{"prs":[` + strings.Join(prs, ",") + `]}}`
}

// prWith is a valid PR object with field replacing the one of the same key.
func prWith(field string) string {
	fields := map[string]string{"number": `"number":1`, "ci": `"ci":"success"`, "codex": `"codex":"approved"`, "merge": `"merge":"clean"`}
	key, _, _ := strings.Cut(strings.Trim(field, `"`), `"`)
	if _, ok := fields[key]; ok {
		fields[key] = field
	} else {
		fields["extra"] = field
	}
	parts := make([]string, 0, len(fields))
	for _, k := range []string{"number", "ci", "codex", "merge", "extra"} {
		if f, ok := fields[k]; ok {
			parts = append(parts, f)
		}
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// TestDecodeRefusesTimesThatAreNotRFC3339: every time in the contract (the
// snapshot's at, the boss's start, each agent's stage start) is an RFC 3339
// date-time with its two-digit fields, an upper-case T and zone, a '.'
// before any fraction and an offset within ±23:59. Go's time package accepts
// some of these; the contract does not.
func TestDecodeRefusesTimesThatAreNotRFC3339(t *testing.T) {
	t.Parallel()

	at := func(lit string) string { return `{"v":1,"team":"t","at":` + lit + `}` }
	start := func(lit string) string {
		return `{"v":1,"team":"t","boss":{"name":"boss","status":"idle","started_at":` + lit + `}}`
	}
	stage := func(lit string) string {
		return `{"v":1,"team":"t","groups":[{"name":"g","agents":[{"name":"a","status":"idle","stage_started_at":` + lit + `}]}]}`
	}
	idle := func(lit string) string {
		return `{"v":1,"team":"t","groups":[{"name":"g","agents":[{"name":"a","status":"idle","idle_since":` + lit + `}]}]}`
	}
	bossIdle := func(lit string) string {
		return `{"v":1,"team":"t","boss":{"name":"boss","status":"idle","idle_since":` + lit + `}}`
	}
	stageAt := func(lit string) string {
		return `{"v":1,"team":"t","groups":[{"name":"g","agents":[{"name":"a","status":"idle","stage":"x","stage_at":` + lit + `}]}]}`
	}
	bossStageAt := func(lit string) string {
		return `{"v":1,"team":"t","boss":{"name":"boss","status":"idle","stage":"x","stage_at":` + lit + `}}`
	}
	tests := map[string]string{
		"a date without a time":       `"2026-10-09"`,
		"a time without a zone":       `"2026-10-09T17:19:00"`,
		"a space for T":               `"2026-10-09 17:19:00Z"`,
		"lower-case t and z":          `"2026-10-09t17:19:00z"`,
		"a one-digit hour":            `"2026-10-09T7:19:00Z"`,
		"hour 24":                     `"2026-10-09T24:00:00Z"`,
		"february 30":                 `"2026-02-30T00:00:00Z"`,
		"a leap second":               `"2026-12-31T23:59:60Z"`,
		"an offset past 23 hours":     `"2026-10-09T17:19:00+24:00"`,
		"a comma before the fraction": `"2026-10-09T17:19:00,5Z"`,
		"a five-digit year":           `"+10000-01-01T00:00:00Z"`,
		"an empty time":               `""`,
		"a time as a number":          `1760030340`,
		"a time as an object":         `{}`,
		"a time with a NUL":           `"2026-10-09T17:19:00Z\u0000"`,
		"trailing text":               `"2026-10-09T17:19:00Z later"`,
		"a trailing newline":          `"2026-10-09T17:19:00Z\n"`,
		"full-width digits":           `"２０２６-10-09T17:19:00Z"`,
		"a time with invalid UTF-8":   "\"2026-10-09T17:19:00Z\xff\"",
		"a truncated multibyte":       "\"2026-10-09T17:19:00Z\xe2\x82\"",
		"an escaped lone surrogate":   `"2026-10-09T17:19:00Z\ud800"`,
		"a byte-order mark":           "\"\xef\xbb\xbf2026-10-09T17:19:00Z\"",
		"a negative year":             `"-0001-01-01T00:00:00Z"`,
	}
	for name, lit := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for field, doc := range map[string]string{
				"at": at(lit), "started_at": start(lit), "stage_started_at": stage(lit), "idle_since": idle(lit), "boss idle_since": bossIdle(lit),
				"stage_at": stageAt(lit), "boss stage_at": bossStageAt(lit),
			} {
				_, err := snapshot.Decode(strings.NewReader(doc))
				require.ErrorIs(t, err, snapshot.ErrInvalid, "%s %s", field, lit)
			}
		})
	}
}

// TestEnumsValid: each of the PR enums accepts its own values and nothing
// else, the empty string included.
func TestEnumsValid(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		valid func(string) bool
		good  []string
	}{
		"ci":    {valid: func(s string) bool { return snapshot.CIState(s).Valid() }, good: []string{"pending", "success", "failure", "unknown"}},
		"codex": {valid: func(s string) bool { return snapshot.CodexState(s).Valid() }, good: []string{"pending", "approved", "findings", "unknown"}},
		"merge": {valid: func(s string) bool { return snapshot.MergeState(s).Valid() }, good: []string{"clean", "blocked", "behind", "dirty", "draft", "unstable", "has_hooks", "unknown"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, s := range tc.good {
				assert.True(t, tc.valid(s), s)
				assert.False(t, tc.valid(strings.ToUpper(s)), strings.ToUpper(s))
			}
			// Spellings that are not the contract's: other words, padding,
			// a byte-order mark, an invalid byte, a NUL, a newline and a
			// full-width letter.
			for _, s := range []string{"", "ok", "working", " pending", "\ufeffpending", "pend\xffing", "pending\xe2\x82", "pending\x00", "pending\n", "ｐending"} {
				assert.False(t, tc.valid(s), "%q", s)
			}
		})
	}
}

func TestValidColor(t *testing.T) {
	t.Parallel()

	tests := map[string]bool{
		"#bd93f9": true, "#BD93F9": true, "#000000": true,
		"": false, "bd93f9": false, "#fff": false, "#bd93f9ff": false, "#gg0000": false,
		"12": false, "purple": false, "#bd93f9\n": false, " #bd93f9": false,
		"#ｂd93f9": false, "#bd93f\xff": false, "#bd93f\xe9": false, "#bd93\xe2\x82": false,
		"\ufeff#bd93f9": false, "#bd93f9\x00": false,
	}
	for in, want := range tests {
		t.Run(in, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, want, snapshot.ValidColor(in))
		})
	}
}

// padTo pads doc with trailing JSON whitespace to exactly n bytes.
func padTo(doc string, n int) string {
	return doc + strings.Repeat(" ", n-len(doc))
}

// utf16le is s encoded as UTF-16, little-endian, without a byte-order mark.
func utf16le(s string) string {
	var b strings.Builder
	for _, u := range utf16.Encode([]rune(s)) {
		b.WriteByte(byte(u))
		b.WriteByte(byte(u >> 8))
	}
	return b.String()
}

// nested is a snapshot whose team is depth nested empty arrays.
func nested(depth int) string {
	return `{"v":1,"team":` + strings.Repeat("[", depth) + strings.Repeat("]", depth) + `,"groups":[]}`
}

// TestDecodeText: string values (the team, group names, agent names) arrive
// as the text the reader holds. Bytes that are not UTF-8 become U+FFFD;
// control characters are kept, for the renderer to neutralise.
func TestDecodeText(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		literal string // the team value, as JSON
		want    string
	}{
		"non-ASCII text":                     {literal: `"日本語 ✔"`, want: "日本語 ✔"},
		"invalid UTF-8 becomes U+FFFD":       {literal: "\"a\xffb\"", want: "a\ufffdb"},
		"a truncated multibyte sequence":     {literal: "\"a\xe2\x82\"", want: "a\ufffd\ufffd"},
		"Latin-1 bytes become U+FFFD":        {literal: "\"caf\xe9\"", want: "caf\ufffd"},
		"mixed valid and invalid bytes":      {literal: "\"é\xff日\"", want: "é\ufffd日"},
		"an escaped lone surrogate":          {literal: `"a\ud800b"`, want: "a\ufffdb"},
		"an escaped NUL is kept":             {literal: `"a\u0000b"`, want: "a\x00b"},
		"a newline and a tab are kept":       {literal: `"a\nb\tc"`, want: "a\nb\tc"},
		"an escape sequence is kept as text": {literal: `"a\u001b[2Jb"`, want: "a\x1b[2Jb"},
		"a byte-order mark inside is kept":   {literal: "\"\xef\xbb\xbfa\"", want: "\ufeffa"},
		"a decomposed name is kept":          {literal: `"cafe\u0301"`, want: "cafe\u0301"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// The same literal as the team, a group's name, an agent's
			// name, its tab and its agent (A68): every string field goes
			// through the same decoder, and Validate accepts each spelling
			// as a name, and as a kind herdr may send.
			l := tc.literal
			got, err := snapshot.Decode(strings.NewReader(
				`{"v":1,"team":` + l + `,"groups":[{"name":` + l + `,"agents":[{"name":` + l + `,"tab_id":` + l + `,"status":"idle","agent":` + l + `}]}]}`))
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Team)
			require.Len(t, got.Groups, 1)
			assert.Equal(t, tc.want, got.Groups[0].Name)
			require.Len(t, got.Groups[0].Agents, 1)
			assert.Equal(t, tc.want, got.Groups[0].Agents[0].Name)
			assert.Equal(t, tc.want, got.Groups[0].Agents[0].TabID)
			assert.Equal(t, tc.want, got.Groups[0].Agents[0].Kind)
		})
	}
}

func TestStatusValid(t *testing.T) {
	t.Parallel()

	tests := map[snapshot.Status]bool{
		snapshot.StatusWorking: true,
		snapshot.StatusIdle:    true,
		snapshot.StatusBlocked: true,
		snapshot.StatusDone:    true,
		snapshot.StatusReady:   true,
		snapshot.StatusUnknown: true,
		"":                     false,
		"Working":              false,
		"asleep":               false,
	}
	for status, want := range tests {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, want, status.Valid())
		})
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

// TestFileSourceRereadsOnEveryCall: the fixture source stands in for the
// daemon, so an edited file must show up on the next poll without a restart.
func TestFileSourceRereadsOnEveryCall(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "snap.json")
	src := snapshot.FileSource{Path: path}

	writeFile(t, path, `{"v":1,"team":"first","groups":[]}`)
	got, err := src.Snapshot(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "first", got.Team)

	writeFile(t, path, `{"v":1,"team":"second","groups":[]}`)
	got, err = src.Snapshot(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "second", got.Team)
}

func TestFileSourceFailures(t *testing.T) {
	t.Parallel()

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	tests := map[string]struct {
		body string // written to the file unless empty
		ctx  context.Context
		want error
	}{
		"missing file":      {ctx: context.Background(), want: snapshot.ErrUnavailable},
		"invalid contents":  {body: `{"v":1,"team":"t","groups":[],"x":1}`, ctx: context.Background(), want: snapshot.ErrInvalid},
		"unsupported":       {body: `{"v":9}`, ctx: context.Background(), want: snapshot.ErrUnsupportedVersion},
		"cancelled context": {body: `{"v":1,"team":"t","groups":[]}`, ctx: cancelled, want: context.Canceled},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "snap.json")
			if tc.body != "" {
				writeFile(t, path, tc.body)
			}
			_, err := snapshot.FileSource{Path: path}.Snapshot(tc.ctx)
			require.ErrorIs(t, err, tc.want)
		})
	}
}

// TestUnnamedIsLeftOutUnlessSet: a writer leaves unnamed out for a row
// whose Name is an agent name, so every snapshot written before the key
// existed still means what it meant; set, it survives a round trip.
func TestUnnamedIsLeftOutUnlessSet(t *testing.T) {
	t.Parallel()

	named, err := json.Marshal(snapshot.Agent{Name: "pee01", PaneID: "w2:p1", Status: snapshot.StatusIdle})
	require.NoError(t, err)
	assert.NotContains(t, string(named), "unnamed")
	assert.NotContains(t, string(named), "model", "a model not reported is left out")

	doc := snapshot.Snapshot{V: snapshot.Version, Team: "t", Groups: []snapshot.Group{{Name: "g", Agents: []snapshot.Agent{
		{Name: "notes", PaneID: "w2:p3", Status: snapshot.StatusUnknown, Unnamed: true},
	}}}}
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	got, err := snapshot.Decode(bytes.NewReader(raw))
	require.NoError(t, err)
	assert.True(t, got.Groups[0].Agents[0].Unnamed)
}

// TestShellIsLeftOutUnlessSet: a writer leaves shell out for an agent's row,
// so every snapshot written before the key existed still means what it
// meant (ADR-001 A38); set, it survives a round trip.
func TestShellIsLeftOutUnlessSet(t *testing.T) {
	t.Parallel()

	agent, err := json.Marshal(snapshot.Agent{Name: "scratch", Unnamed: true, PaneID: "w2:p1", Status: snapshot.StatusIdle})
	require.NoError(t, err)
	assert.NotContains(t, string(agent), "shell")

	doc := snapshot.Snapshot{V: snapshot.Version, Team: "t", Groups: []snapshot.Group{{Name: "g", Agents: []snapshot.Agent{
		{Name: "notes", PaneID: "w2:p3", Status: snapshot.StatusUnknown, Unnamed: true, Shell: true},
	}}}}
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"shell":true`)
	got, err := snapshot.Decode(bytes.NewReader(raw))
	require.NoError(t, err)
	assert.True(t, got.Groups[0].Agents[0].Shell)

	old, err := snapshot.Decode(strings.NewReader(valid))
	require.NoError(t, err)
	for _, g := range old.Groups {
		for _, a := range g.Agents {
			assert.False(t, a.Shell, "a document without the key has no shells")
		}
	}
}

// TestTabAndIdleAreLeftOutUnlessSet: a writer leaves tab_id and idle_since
// out when they are not reported (ADR-001 A37), so a snapshot from before
// the keys existed decodes to the same agent; set, both survive a round
// trip, the boss's included.
func TestTabAndIdleAreLeftOutUnlessSet(t *testing.T) {
	t.Parallel()

	bare, err := json.Marshal(snapshot.Agent{Name: "pee01", PaneID: "w2:p1", Status: snapshot.StatusWorking})
	require.NoError(t, err)
	assert.NotContains(t, string(bare), "tab_id")
	assert.NotContains(t, string(bare), "idle_since")

	since := time.Date(2026, 10, 9, 17, 12, 30, 0, time.UTC)
	agent := snapshot.Agent{Name: "pee03", PaneID: "w2:p3", TabID: "w2:t3", Status: snapshot.StatusIdle, IdleSince: &since}
	doc := snapshot.Snapshot{
		V: snapshot.Version, At: since, Team: "t",
		Boss:   &snapshot.Boss{Agent: snapshot.Agent{Name: "boss", PaneID: "w1:p1", TabID: "w1:t1", Status: snapshot.StatusDone, IdleSince: &since}},
		Groups: []snapshot.Group{{Name: "g", Agents: []snapshot.Agent{agent}}},
	}
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	got, err := snapshot.Decode(bytes.NewReader(raw))
	require.NoError(t, err)
	assert.Equal(t, doc, got)
}

// TestStageAtAndStaleAreLeftOutUnlessSet: a writer leaves stage_at and
// stage_stale out when not reported (ADR-001 A42), so a snapshot from before
// the keys existed decodes to the same agent, a current stage; set, both
// survive a round trip, the boss's included.
func TestStageAtAndStaleAreLeftOutUnlessSet(t *testing.T) {
	t.Parallel()

	bare, err := json.Marshal(snapshot.Agent{Name: "pee01", PaneID: "w2:p1", Status: snapshot.StatusIdle, Stage: "build_test"})
	require.NoError(t, err)
	assert.NotContains(t, string(bare), "stage_at")
	assert.NotContains(t, string(bare), "stage_stale")

	at := time.Date(2026, 10, 9, 17, 12, 30, 0, time.UTC)
	agent := snapshot.Agent{Name: "pee03", PaneID: "w2:p3", Status: snapshot.StatusIdle, Stage: "build_test", StageAt: &at, StageStale: true}
	doc := snapshot.Snapshot{
		V: snapshot.Version, At: at, Team: "t",
		Boss:   &snapshot.Boss{Agent: snapshot.Agent{Name: "boss", PaneID: "w1:p1", Status: snapshot.StatusDone, Stage: "waiting", StageAt: &at, StageStale: true}},
		Groups: []snapshot.Group{{Name: "g", Agents: []snapshot.Agent{agent, {Name: "pee04", PaneID: "w2:p4", Status: snapshot.StatusIdle, Stage: "x", StageAt: &at}}}},
	}
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"stage_at":"2026-10-09T17:12:30Z","stage_stale":true`)
	got, err := snapshot.Decode(bytes.NewReader(raw))
	require.NoError(t, err)
	assert.Equal(t, doc, got)
}

// TestKindIsLeftOutUnlessSet: a writer leaves agent out when herdr detects
// none (ADR-001 A68), so a snapshot from before the key existed decodes to
// the same rows, none of them with a kind; set, it survives a round trip,
// the boss's included, and a kind this build does not know is kept as sent.
func TestKindIsLeftOutUnlessSet(t *testing.T) {
	t.Parallel()

	bare, err := json.Marshal(snapshot.Agent{Name: "pee01", PaneID: "w2:p1", Status: snapshot.StatusIdle})
	require.NoError(t, err)
	assert.NotContains(t, string(bare), `"agent"`)

	doc := snapshot.Snapshot{
		V: snapshot.Version, Team: "t",
		Boss: &snapshot.Boss{Agent: snapshot.Agent{Name: "boss", PaneID: "w1:p1", Status: snapshot.StatusWorking, Kind: "codex"}},
		Groups: []snapshot.Group{{Name: "g", Agents: []snapshot.Agent{
			{Name: "pee01", PaneID: "w2:p1", Status: snapshot.StatusWorking, Kind: "claude", Model: "claude-opus-5-5"},
			{Name: "pee02", PaneID: "w2:p2", Status: snapshot.StatusUnknown, Kind: "codex"},
			{Name: "pee03", PaneID: "w2:p3", Status: snapshot.StatusIdle, Kind: "gemini"},
			{Name: "notes", PaneID: "w2:p4", Status: snapshot.StatusUnknown, Unnamed: true, Shell: true},
		}}},
	}
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"name":"boss","pane_id":"w1:p1","status":"working","agent":"codex"`)
	assert.Contains(t, string(raw), `"status":"unknown","agent":"codex"`)
	assert.NotContains(t, string(raw), `"shell":true,"agent"`)
	got, err := snapshot.Decode(bytes.NewReader(raw))
	require.NoError(t, err)
	assert.Equal(t, doc, got)

	old, err := snapshot.Decode(strings.NewReader(strings.ReplaceAll(valid, `"agent": "claude", `, "")))
	require.NoError(t, err)
	assert.Empty(t, old.Boss.Kind, "a document without the key reports no agent")
	for _, g := range old.Groups {
		for _, a := range g.Agents {
			assert.Empty(t, a.Kind, "a document without the key reports no agent")
		}
	}
}

// TestHeldIsLeftOutUnlessSet: a writer leaves held out when no slot is held
// (ADR-001 A40), so a snapshot with none reads as one written before the key
// existed; set, it survives a round trip.
func TestHeldIsLeftOutUnlessSet(t *testing.T) {
	t.Parallel()

	none, err := json.Marshal(snapshot.Slots{Used: 1, Total: 2})
	require.NoError(t, err)
	assert.JSONEq(t, `{"used":1,"total":2}`, string(none))

	doc := snapshot.Snapshot{V: snapshot.Version, Team: "t", Groups: []snapshot.Group{}, Project: &snapshot.Project{Slots: &snapshot.Slots{Used: 1, Total: 3, Held: 1}}}
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	got, err := snapshot.Decode(bytes.NewReader(raw))
	require.NoError(t, err)
	require.NotNil(t, got.Project)
	assert.Equal(t, &snapshot.Slots{Used: 1, Total: 3, Held: 1}, got.Project.Slots)
}

// TestBoardUnreadIsLeftOutUnlessSet: a writer leaves board_unread out when
// nothing is unread (ADR-001 A60), so a snapshot with none reads as one
// written before the key existed; set, it survives a round trip, on a
// project that reports nothing else too, as the poll writes it.
func TestBoardUnreadIsLeftOutUnlessSet(t *testing.T) {
	t.Parallel()

	none, err := json.Marshal(snapshot.Project{Color: "#336699"})
	require.NoError(t, err)
	assert.NotContains(t, string(none), "board_unread")

	doc := snapshot.Snapshot{V: snapshot.Version, Team: "t", Groups: []snapshot.Group{}, Project: &snapshot.Project{BoardUnread: 7}}
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	got, err := snapshot.Decode(bytes.NewReader(raw))
	require.NoError(t, err)
	require.NotNil(t, got.Project)
	assert.Equal(t, snapshot.Project{BoardUnread: 7}, *got.Project, "no PRs reported stays not reported")
}

func TestDecodeCheckCounts(t *testing.T) {
	t.Parallel()
	with := func(counts string) string {
		return strings.Replace(valid, `"number": 878`, `"number": 878, "checks":`+counts, 1)
	}
	for _, counts := range []string{`{"passed":2,"failed":0,"waiting":1}`, `{"passed":0,"failed":0,"waiting":0}`} {
		s, err := snapshot.Decode(strings.NewReader(with(counts)))
		require.NoError(t, err)
		raw, err := json.Marshal(s)
		require.NoError(t, err)
		assert.JSONEq(t, with(counts), string(raw))
	}
	for _, counts := range []string{
		`{"passed":9223372036854775808,"failed":0,"waiting":0}`, `{"passed":0,"failed":0,"waiting":1.5}`,
		`null`, `{}`, `{"passed":1,"failed":0}`, `{"passed":1,"waiting":0}`, `{"failed":1,"waiting":0}`,
		`{"passed":-1,"failed":0,"waiting":0}`, `{"passed":1,"failed":-1,"waiting":0}`, `{"passed":0,"failed":0,"waiting":-1}`,
		`{"passed":null,"failed":0,"waiting":0}`, `{"passed":1,"failed":null,"waiting":0}`, `{"passed":0,"failed":0,"waiting":null}`,
		`{"passed":1,"failed":0,"waiting":0,"extra":1}`, `{"passed":1,"failed":0,"waiting":0,"passed":2}`,
	} {
		_, err := snapshot.Decode(strings.NewReader(with(counts)))
		assert.ErrorIs(t, err, snapshot.ErrInvalid, counts)
	}
}
