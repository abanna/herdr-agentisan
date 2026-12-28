package daemon

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"modernc.org/sqlite"

	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/report"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
)

// BoardCaller is where a board op's caller runs, for the tests.
type BoardCaller = boardCaller

// ServeBoard serves the board ops alone on st, each caller placed with
// place, on a socket of its own in dir. stop ends it as a daemon stops:
// the ops' context first, then the server, once every op has answered.
// waiting reports how many board waits are in force. Every boss's mail is
// posted on its board.
func ServeBoard(t testing.TB, dir string, st *store.Store, place func(context.Context, Peer) (BoardCaller, error)) (socket string, stop func(), waiting func() int) {
	t.Helper()
	return ServeWakes(t, dir, st, place, func(string) notice.Delivery { return notice.DeliverBoard })
}

// ServeWakes is ServeBoard for bosses whose mail goes where delivery says.
func ServeWakes(t testing.TB, dir string, st *store.Store, place func(context.Context, Peer) (BoardCaller, error), delivery func(string) notice.Delivery) (socket string, stop func(), waiting func() int) {
	t.Helper()
	opsCtx, stopOps := context.WithCancel(context.Background())
	socket = filepath.Join(dir, "d.sock")
	b := newBoard(st, place)
	b.delivery = delivery
	ops := b.ops()
	for name, o := range ops {
		run := o.run
		o.run = func(ctx context.Context, args json.RawMessage) (any, error) {
			return run(context.WithValue(ctx, boardRequestKey{}, new(int)), args)
		}
		ops[name] = o
	}
	srv, err := listen(opsCtx, socket, func() HealthInfo { return HealthInfo{} }, nil, nil, ops, zerolog.Nop())
	if err != nil {
		stopOps()
		t.Fatalf("serve the board ops: %v", err)
	}
	var once sync.Once
	stop = func() { once.Do(func() { stopOps(); srv.close() }) }
	t.Cleanup(stop)
	waiting = func() int {
		n := 0
		b.waits.Range(func(_, _ any) bool {
			n++
			return true
		})
		return n
	}
	return socket, stop, waiting
}

type boardRequestKey struct{}

// BoardRequest tells one request to a served board from another: every
// placement of a request's caller gets the same one.
func BoardRequest(ctx context.Context) any { return ctx.Value(boardRequestKey{}) }

// PlaceBoardCaller is the daemon's placement of a board op's caller (A60).
func PlaceBoardCaller(view func() (*team.Model, map[string]string), c paneProber, stat report.StatFunc, uid int) func(context.Context, Peer) (BoardCaller, error) {
	return placeBoardCaller(view, c, stat, uid)
}

// ServeWaits serves board.wait alone at path: answer is given each request
// and returns the result, or the code it is refused with.
func ServeWaits(t testing.TB, path string, answer func(BoardWaitRequest) (BoardStateResult, string)) {
	t.Helper()
	srv, err := listen(context.Background(), path, func() HealthInfo { return HealthInfo{} }, nil, nil, map[string]op{OpBoardWait: {
		budget: boardWaitBudget,
		run: func(_ context.Context, args json.RawMessage) (any, error) {
			var req BoardWaitRequest
			if err := json.Unmarshal(args, &req); err != nil {
				return nil, err
			}
			res, code := answer(req)
			if code != "" {
				return nil, errors.New(code)
			}
			return res, nil
		},
		code: func(err error) string { return err.Error() },
	}}, zerolog.Nop())
	if err != nil {
		t.Fatalf("serve board.wait: %v", err)
	}
	t.Cleanup(srv.close)
}

// WaitOn is a board wait on st with ctx, its caller placed with place.
func WaitOn(ctx context.Context, st *store.Store, place func(context.Context, Peer) (BoardCaller, error), req BoardWaitRequest) (BoardStateResult, error) {
	return newBoard(st, place).wait(ctx, req)
}

// FailBoardInserts makes the board refuse every post inserted into the
// state.db at dbPath, or those matching when, an SQL condition on NEW,
// until drop is called; the test's cleanup calls it too. It works on a
// connection of its own, as the daemon's store holds its only one, so the
// trigger is not TEMP.
func FailBoardInserts(t testing.TB, dbPath, when string) (drop func()) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatalf("open %s: %v", dbPath, err)
	}
	cond := ""
	if when != "" {
		cond = " WHEN " + when
	}
	if _, err := db.ExecContext(context.Background(), "CREATE TRIGGER test_board_insert_fails BEFORE INSERT ON board_posts"+cond+
		" BEGIN SELECT RAISE(ABORT, 'test: the board refuses this post'); END"); err != nil {
		_ = db.Close()
		t.Fatalf("create the failing trigger: %v", err)
	}
	var once sync.Once
	drop = func() {
		once.Do(func() {
			defer db.Close() //nolint:errcheck // test cleanup
			if _, err := db.ExecContext(context.Background(), "DROP TRIGGER test_board_insert_fails"); err != nil {
				t.Errorf("drop the failing trigger: %v", err)
			}
		})
	}
	t.Cleanup(drop)
	return drop
}

// sleepFunc is the SQL function SlowBoardInserts' trigger calls: it sleeps
// for its argument, in nanoseconds. The driver gives a function only to
// the connections it opens afterwards, so it is registered before any test
// opens a state.db.
const sleepFunc = "test_sleep_ns"

func init() {
	sqlite.MustRegisterScalarFunction(sleepFunc, 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		ns, _ := args[0].(int64)
		time.Sleep(time.Duration(ns))
		return nil, nil
	})
}

// SlowBoardInserts makes each post inserted into the state.db at dbPath take
// per longer, until drop is called; the test's cleanup calls it too. Its
// trigger is not TEMP, for FailBoardInserts' reason.
func SlowBoardInserts(t testing.TB, dbPath string, per time.Duration) (drop func()) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatalf("open %s: %v", dbPath, err)
	}
	if _, err := db.ExecContext(context.Background(), fmt.Sprintf("CREATE TRIGGER test_board_insert_slow BEFORE INSERT ON board_posts"+
		" BEGIN SELECT %s(%d); END", sleepFunc, per.Nanoseconds())); err != nil {
		_ = db.Close()
		t.Fatalf("create the slow trigger: %v", err)
	}
	var once sync.Once
	drop = func() {
		once.Do(func() {
			defer db.Close() //nolint:errcheck // test cleanup
			if _, err := db.ExecContext(context.Background(), "DROP TRIGGER test_board_insert_slow"); err != nil {
				t.Errorf("drop the slow trigger: %v", err)
			}
		})
	}
	t.Cleanup(drop)
	return drop
}
