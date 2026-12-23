package store_test

import (
	"database/sql"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/store"
)

// TestUpgradeFromTheFirstSchema is the live state.db's path: a database at
// schema 1, with workers, handoffs and focus history in it, opened by this
// build is migrated in place to the newest schema. Every row survives, the
// inbox is there and takes a message, and the board a post. The worker has no terminal (A35),
// so it binds nothing until the team poll judges it, and its pending
// handoff, which has no generation, cannot complete: it can only fail.
func TestUpgradeFromTheFirstSchema(t *testing.T) {
	t.Parallel()
	first, err := os.ReadFile("migrations/0001_init.sql")
	require.NoError(t, err)
	path := dbPath(t)
	v1, err := store.OpenWith(t.Context(), path, fstest.MapFS{"0001_init.sql": {Data: first}})
	require.NoError(t, err)
	require.Equal(t, 1, v1.UserVersion())
	_, err = store.DB(v1).ExecContext(t.Context(),
		"INSERT INTO workers (logical_id, project, grp, pane_id, generation, status, created_at) VALUES ('w', 'agentisan', 'coders', 'w14:p2', 2, 'active', 0)")
	require.NoError(t, err)
	_, err = store.DB(v1).ExecContext(t.Context(), `INSERT INTO handoffs (id, logical_id, old_pane, new_pane, state, created_at, updated_at) VALUES
	(1, 'w', 'w14:p1', 'w14:p2', 'acknowledged', 1, 2), (2, 'w', 'w14:p2', 'w14:p3', 'pending', 3, 3)`)
	require.NoError(t, err)
	require.NoError(t, v1.RecordFocus(t.Context(), "w14:p2", t1))
	require.NoError(t, v1.Close())

	s := open(t, path)
	assert.Equal(t, store.SchemaVersion(), s.UserVersion())
	assert.Equal(t, 14, s.UserVersion())
	row, err := s.WorkerRow(t.Context(), "w")
	require.NoError(t, err)
	assert.Nil(t, row.Routing, "a worker bound before 0005 was not launched by routing")
	ws, err := s.Workers(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []store.Worker{{LogicalID: "w", Project: "agentisan", Group: "coders", PaneID: "w14:p2", Generation: 2, Status: "active", HandoffPending: true}}, ws)
	var handoffs int
	require.NoError(t, store.DB(s).QueryRowContext(t.Context(), "SELECT count(*) FROM handoffs").Scan(&handoffs))
	assert.Equal(t, 2, handoffs)
	require.ErrorIs(t, s.CompleteHandoff(t.Context(), 2, t1), store.ErrNotBound, "begun with no generation to complete onto")
	require.NoError(t, s.FailHandoff(t.Context(), 2, t1))
	focus, err := s.RecentFocus(t.Context(), store.FocusCap)
	require.NoError(t, err)
	require.Len(t, focus, 1)
	assert.Equal(t, int64(2), send(t, s, worker("w"), boss, "after the upgrade").Generation)
	board, err := s.BoardStatus(t.Context(), "agentisan", store.ReaderBoss)
	require.NoError(t, err)
	assert.Equal(t, store.BoardState{}, board, "0007's board starts empty")
	assert.Equal(t, int64(1), post(t, s, teamPost("agentisan", "w", "after the upgrade")).Seq)
}

// TestUpgradeTakesEachProviderFromItsRouting is the live state.db's path
// into 0008: a row routing launched gets its decision's provider, the one it
// runs, and a row it did not launch has none, since nothing records which
// agent it was launched as (A66).
func TestUpgradeTakesEachProviderFromItsRouting(t *testing.T) {
	t.Parallel()
	seven := fstest.MapFS{}
	for _, name := range []string{
		"0001_init.sql", "0002_messages.sql", "0003_worker_identity.sql", "0004_github_notices.sql",
		"0005_worker_routing.sql", "0006_github_seeded_kinds.sql", "0007_board.sql",
	} {
		raw, err := os.ReadFile(filepath.Join("migrations", name)) // #nosec G304 -- this package's own migrations
		require.NoError(t, err)
		seven[name] = &fstest.MapFile{Data: raw}
	}
	path := dbPath(t)
	v7, err := store.OpenWith(t.Context(), path, seven)
	require.NoError(t, err)
	require.Equal(t, 7, v7.UserVersion())
	_, err = store.DB(v7).ExecContext(t.Context(), `INSERT INTO workers (logical_id, project, grp, pane_id, terminal_id, generation, status, created_at,
	routed_at, routed_role, routed_provider, routed_binding, routed_model_id, routed_effort, assignment_digest, policy_version) VALUES
	('ha-review-1', 'ha', 'review', 'w14:p3', 'term_r', 0, 'active', 0, 1, 'code_review', 'codex', 'codex_strong', 'gpt-6.1-sol', 'high', '', 'v1-0123456789ab'),
	('ha-coder-1', 'ha', 'coder', 'w14:p4', 'term_c', 0, 'active', 0, 1, 'coder', 'claude', 'claude_mid', 'claude-sonnet-5-5', 'high', '', 'v1-0123456789ab');
INSERT INTO workers (logical_id, project, grp, pane_id, terminal_id, generation, status, created_at) VALUES
	('ha-qa-1', 'ha', 'qa', 'w14:p5', 'term_q', 0, 'active', 0)`)
	require.NoError(t, err)
	require.NoError(t, v7.Close())

	s := open(t, path)
	for id, want := range map[string]string{"ha-review-1": "codex", "ha-coder-1": "claude", "ha-qa-1": ""} {
		row, err := s.WorkerRow(t.Context(), id)
		require.NoError(t, err)
		assert.Equal(t, want, row.Provider, id)
	}
	live, err := s.Workers(t.Context())
	require.NoError(t, err)
	providers := map[string]string{}
	for _, w := range live {
		providers[w.LogicalID] = w.Provider
	}
	assert.Equal(t, map[string]string{"ha-coder-1": "claude", "ha-qa-1": "", "ha-review-1": "codex"}, providers)
}

// TestUpgradeKeepsTheGitHubSeed is the live state.db's path into 0006: a
// repo the GitHub notices seeded at schema 5 stays seeded, with its open
// PRs and events, and no kind of its own marked, so the reviews' first
// collection still seeds them (A45).
func TestUpgradeKeepsTheGitHubSeed(t *testing.T) {
	t.Parallel()
	five := fstest.MapFS{}
	for _, name := range []string{"0001_init.sql", "0002_messages.sql", "0003_worker_identity.sql", "0004_github_notices.sql", "0005_worker_routing.sql"} {
		raw, err := os.ReadFile(filepath.Join("migrations", name)) // #nosec G304 -- this package's own migrations
		require.NoError(t, err)
		five[name] = &fstest.MapFile{Data: raw}
	}
	path := dbPath(t)
	v5, err := store.OpenWith(t.Context(), path, five)
	require.NoError(t, err)
	require.Equal(t, 5, v5.UserVersion())
	_, err = store.DB(v5).ExecContext(t.Context(), `INSERT INTO github_seeded VALUES ('agentisan', 'nerds-run/agentisan-skills', 1, 1);
INSERT INTO github_open VALUES ('agentisan', 'nerds-run/agentisan-skills', 1006, 1, 1);
INSERT INTO github_seen VALUES ('agentisan', 'nerds-run/agentisan-skills', 1006, 'ci_passed', 'afa239d', 1, 1)`)
	require.NoError(t, err)
	require.NoError(t, v5.Close())

	s := open(t, path)
	got, err := s.GitHub(t.Context(), "agentisan", "nerds-run/agentisan-skills")
	require.NoError(t, err)
	assert.Equal(t, store.GitHubState{
		Seeded: true, Kinds: map[string]bool{}, Open: []int{1006},
		Seen: map[store.GitHubEvent]bool{{PR: 1006, Kind: "ci_passed", Key: "afa239d"}: true},
	}, got)
}

// queryRows is every row query returns, each its columns' values.
func queryRows(t *testing.T, db *sql.DB, query string, args ...any) [][]any {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query, args...)
	require.NoError(t, err)
	defer rows.Close() //nolint:errcheck // read-only test query
	cols, err := rows.Columns()
	require.NoError(t, err)
	out := [][]any{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		require.NoError(t, rows.Scan(ptrs...))
		out = append(out, vals)
	}
	require.NoError(t, rows.Err())
	return out
}

// sendBefore12 queues a boss's message on a live worker binding using the
// historical schema. Current Send needs the sending teams' table from 0013.
func sendBefore12(t *testing.T, s *store.Store, id, body string) {
	t.Helper()
	res, err := store.DB(s).ExecContext(t.Context(), `INSERT INTO messages (id, recipient_kind, recipient, project, generation, sender_kind, sender, body, created_at, updated_at)
SELECT '01JZ0000000000000000OLDSND', 'worker', logical_id, project, generation, 'boss', ?1, ?2, ?3, ?3
FROM workers WHERE logical_id = ?4 AND retired_at IS NULL`, boss.ID, body, t1.UnixNano(), id)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

func TestUpgradeFrom12DoesNotGuessTheSendingProject(t *testing.T) {
	t.Parallel()
	twelve := fstest.MapFS{}
	for _, name := range []string{
		"0001_init.sql", "0002_messages.sql", "0003_worker_identity.sql", "0004_github_notices.sql",
		"0005_worker_routing.sql", "0006_github_seeded_kinds.sql", "0007_board.sql", "0008_worker_provider.sql",
		"0009_notice_ledger.sql", "0010_notice_counts.sql", "0011_spawn_retry_keys.sql", "0012_board_acks.sql",
	} {
		raw, err := os.ReadFile(filepath.Join("migrations", name)) // #nosec G304 -- this package's own migrations
		require.NoError(t, err)
		twelve[name] = &fstest.MapFile{Data: raw}
	}
	ctx := t.Context()
	path := dbPath(t)
	old, err := store.OpenWith(ctx, path, twelve)
	require.NoError(t, err)
	seedWorker(t, old, "w", "p", 1)
	sendBefore12(t, old, "w", "private")
	_, err = store.DB(old).ExecContext(ctx, "UPDATE messages SET id = ?", chosenID)
	require.NoError(t, err)
	before := message(t, old, chosenID)
	require.NoError(t, old.Close())
	s := open(t, path)
	assert.Equal(t, 14, s.UserVersion())
	assert.Equal(t, before, message(t, s, chosenID))
	assert.Empty(t, queryRows(t, store.DB(s), "SELECT * FROM send_origins"))
	_, err = s.MessageStatus(ctx, chosenID, boss, store.Origin{Project: "agentisan"})
	require.ErrorIs(t, err, store.ErrNoMessage)
}

// keptTables is a query for every row of each table that outlives 0014.
var keptTables = map[string]string{
	"board_marks":         "SELECT * FROM board_marks ORDER BY rowid",
	"board_posts":         "SELECT * FROM board_posts ORDER BY rowid",
	"focus":               "SELECT * FROM focus ORDER BY rowid",
	"github_open":         "SELECT * FROM github_open ORDER BY rowid",
	"github_seeded":       "SELECT * FROM github_seeded ORDER BY rowid",
	"github_seeded_kinds": "SELECT * FROM github_seeded_kinds ORDER BY rowid",
	"github_seen":         "SELECT * FROM github_seen ORDER BY rowid",
	"handoffs":            "SELECT * FROM handoffs ORDER BY rowid",
	"messages":            "SELECT * FROM messages ORDER BY rowid",
	"send_origins":        "SELECT * FROM send_origins ORDER BY rowid",
	"sqlite_sequence":     "SELECT * FROM sqlite_sequence ORDER BY rowid",
	"workers":             "SELECT * FROM workers ORDER BY rowid",
}

// seedDormant puts a row in each of the eight tables 0014 drops, whose
// writers are gone: a pending notice with its payload, whose triggers make
// both totals, a spawn's key bound to worker w, and both acknowledgements.
const seedDormant = `INSERT INTO notice_identities (capture_id, project, source, kind, repo, pr, receipt_key, state, admitted_at, attempts)
VALUES ('gh1:x', 'ha', 'github', 'ci_failed', 'o/r', 50, 'k', 'pending', 1, 0);
INSERT INTO notice_payloads (capture_id, version, receipt_version, subject, worker, observed_at, text, bytes, digest)
VALUES ('gh1:x', 1, 1, 'o/r#50', '', 1, '#50 CI failed', 13, '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef');
INSERT INTO spawn_requests (retry_key, project, grp, count, model, effort, provider, task_digest, state, created_at)
VALUES ('aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 'ha', 'coder', 1, '', '', '', '', 'running', 1);
INSERT INTO spawn_request_workers (retry_key, seq, logical_id, bound_id, generation) VALUES ('aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 1, 'w', 'w', 1);
INSERT INTO board_acks (seq, project, acked_at) VALUES (1, 'ha', 1);
INSERT INTO board_held_acks (project, boss, through_seq, through_at, acked_at) VALUES ('ha', 'ha-boss', 1, 1, 1)`

// TestUpgradeDropsTheDormantTables (A1, A82) is 0014: a database with a row
// in every table loses the notice ledger's four tables, the retry keys' two
// and the acknowledgements' two, with their triggers and indexes, and keeps
// every other row and object as it was. It starts at 12, where the live
// state.db is, and at 13. The drop cannot be taken back.
func TestUpgradeDropsTheDormantTables(t *testing.T) {
	t.Parallel()
	const dropped = `["notice_identities", "notice_payloads", "notice_counts", "notice_store_counts", "spawn_requests", "spawn_request_workers", "board_acks", "board_held_acks"]`
	files, err := filepath.Glob(filepath.Join("migrations", "*.sql"))
	require.NoError(t, err)
	for _, from := range []int{12, 13} {
		t.Run(strconv.Itoa(from), func(t *testing.T) {
			t.Parallel()
			older := fstest.MapFS{}
			for _, name := range files[:from] {
				raw, err := os.ReadFile(name) // #nosec G304 -- this package's own migrations
				require.NoError(t, err)
				older[filepath.Base(name)] = &fstest.MapFile{Data: raw}
			}
			ctx, path := t.Context(), dbPath(t)
			old, err := store.OpenWith(ctx, path, older)
			require.NoError(t, err)
			require.Equal(t, from, old.UserVersion())
			db := store.DB(old)
			require.NoError(t, old.RecordFocus(ctx, "w14:p2", t1))
			seedWorker(t, old, "w", "w14:p2", 1)
			_, err = db.ExecContext(ctx, "INSERT INTO handoffs (logical_id, old_pane, new_pane, state, created_at, updated_at) VALUES ('w', 'w14:p1', 'w14:p2', 'acknowledged', 1, 2)")
			require.NoError(t, err)
			sendBefore12(t, old, "w", "before 0014")
			post(t, old, teamPost("ha", "w", "before 0014"))
			_, err = old.MarkSeen(ctx, "ha", store.ReaderUser, 1)
			require.NoError(t, err)
			require.NoError(t, old.UpdateGitHub(ctx, store.GitHubUpdate{
				Project: "ha", Repo: "o/r", Collected: true, SeedKinds: []string{"review"}, Open: []int{50},
				Seen: []store.GitHubEvent{{PR: 50, Kind: "ci_failed", Key: "k"}},
			}, t1))
			if from == 13 {
				_, err = db.ExecContext(ctx, "INSERT INTO send_origins SELECT id, 'ha' FROM messages")
				require.NoError(t, err)
			}
			_, err = db.ExecContext(ctx, seedDormant)
			require.NoError(t, err)
			for _, row := range queryRows(t, db, `SELECT 'notice_identities', count(*) FROM notice_identities UNION ALL SELECT 'notice_payloads', count(*) FROM notice_payloads
UNION ALL SELECT 'notice_counts', count(*) FROM notice_counts UNION ALL SELECT 'notice_store_counts', count(*) FROM notice_store_counts
UNION ALL SELECT 'spawn_requests', count(*) FROM spawn_requests UNION ALL SELECT 'spawn_request_workers', count(*) FROM spawn_request_workers
UNION ALL SELECT 'board_acks', count(*) FROM board_acks UNION ALL SELECT 'board_held_acks', count(*) FROM board_held_acks`) {
				require.Equal(t, int64(1), row[1], "%s has a row to lose", row[0])
			}
			// 0013's table and its index are new to a database at 12.
			kept := func(db *sql.DB) (map[string][][]any, [][]any) {
				rows := map[string][][]any{}
				for table, query := range keptTables {
					if table != "send_origins" || from == 13 {
						rows[table] = queryRows(t, db, query)
					}
				}
				return rows, queryRows(t, db, "SELECT type, name, tbl_name, sql FROM sqlite_schema WHERE tbl_name NOT IN (SELECT value FROM json_each(?)) AND (? OR tbl_name <> 'send_origins') ORDER BY type, name", dropped, from == 13)
			}
			rowsBefore, objectsBefore := kept(db)
			for table, rows := range rowsBefore {
				require.NotEmpty(t, rows, "%s has a row before the upgrade", table)
			}
			require.NoError(t, old.Close())

			s := open(t, path)
			db = store.DB(s)
			assert.Equal(t, 14, s.UserVersion())
			assert.Empty(t, queryRows(t, db, "SELECT type, name FROM sqlite_schema WHERE tbl_name IN (SELECT value FROM json_each(?))", dropped), "the eight tables go, with their triggers and indexes")
			rowsAfter, objectsAfter := kept(db)
			assert.Equal(t, rowsBefore, rowsAfter, "every other row survives as it was")
			assert.Equal(t, objectsBefore, objectsAfter, "every other object is as it was")
			tables := []string{}
			for _, row := range queryRows(t, db, "SELECT name FROM sqlite_schema WHERE type = 'table'") {
				tables = append(tables, fmt.Sprint(row[0]))
			}
			assert.ElementsMatch(t, slices.Collect(maps.Keys(keptTables)), tables, "keptTables names every table left")
			assert.Equal(t, [][]any{{"ok"}}, queryRows(t, db, "PRAGMA integrity_check"))
			assert.Empty(t, queryRows(t, db, "PRAGMA foreign_key_check"))
			assert.Equal(t, "after 0014", send(t, s, boss, worker("w"), "after 0014").Body, "the boss's inbox takes a message")
			read, err := s.PeekBoard(ctx, "ha", store.ReaderBoss, nil, false, 1)
			require.NoError(t, err)
			require.Len(t, read.Posts, 1)
			assert.Equal(t, "before 0014", read.Posts[0].Body, "the board is read")
			mark, err := s.MarkSeen(ctx, "ha", store.ReaderBoss, read.Posts[0].Seq)
			require.NoError(t, err)
			assert.Equal(t, read.Posts[0].Seq, mark, "the read mark moves")
		})
	}
}
