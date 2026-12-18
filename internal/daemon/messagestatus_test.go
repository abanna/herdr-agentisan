package daemon_test

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

const savedID = "01J00000000000000000000001"

func asSender(th *teamHerdr, pane string) {
	for _, id := range []string{"w14:p1", "w14:p2", "w2:p1"} {
		th.setShell(id, 0, false)
	}
	if pane != "" {
		th.setShell(pane, uint32(os.Getpid()), false) //nolint:gosec // the test's pid fits
	}
}

func sendID(body string) map[string]any {
	return map[string]any{"to": "ha-boss", "body": body, "message_id": savedID, "caller_pane": "w14:p1"}
}

func TestTwoIdenticalUnkeyedSendsStayTwoMessages(t *testing.T) {
	t.Parallel()
	th, p, dir := haTeam(t)
	serving(t, teamOpts(t, dir, th, workforceConfig(t)), th.fakeHerdr)
	var ids []string
	for range 2 {
		data, err := daemon.Workforce(t.Context(), socketPath(t, dir, th.path), daemon.OpSend,
			workforce.SendRequest{To: "boss", Body: "stop", CallerPane: "w14:p2"})
		require.NoError(t, err)
		var res workforce.SendResult
		require.NoError(t, json.Unmarshal(data, &res))
		ids = append(ids, res.ID)
		assert.Contains(t, p.next(t).Text, res.ID)
	}
	assert.NotEqual(t, ids[0], ids[1])
	assert.Equal(t, ids, messageIDs(t, dir, th)())
}

func TestSendWithPreassignedIDLostAnswerThenRead(t *testing.T) {
	t.Parallel()
	th, p, dir := haTeam(t)
	st := stateStore(t, dir, th)
	asSender(th, "w14:p2")
	serving(t, teamOpts(t, dir, th, workforceConfig(t)), th.fakeHerdr)
	sock := socketPath(t, dir, th.path)
	relay := filepath.Join(shortDir(t), "drop")
	ctx := t.Context()
	// Decode the real daemon's complete answer here, then close the client
	// connection without forwarding a byte of it.
	serveConns(t, relay, func(_ int32, conn net.Conn, _ <-chan struct{}) {
		var req struct {
			Op   string
			Args json.RawMessage
		}
		if assert.NoError(t, json.NewDecoder(conn).Decode(&req)) {
			data, err := daemon.Workforce(ctx, sock, req.Op, req.Args)
			if assert.NoError(t, err) {
				assert.Contains(t, string(data), savedID)
				assert.Contains(t, string(data), "queued")
			}
		}
	})
	_, err := daemon.Workforce(ctx, relay, daemon.OpSend, sendID("stop"))
	require.Error(t, err)
	assert.NotErrorIs(t, err, daemon.ErrNotSent)
	read := func() []byte {
		data, err := daemon.Workforce(ctx, sock, "message.status", map[string]string{"id": savedID})
		require.NoError(t, err)
		return data
	}
	first := read()
	assert.Contains(t, string(first), savedID)
	assert.Contains(t, p.next(t).Text, "[msg "+savedID+" from ha-coder-1] stop")
	eventuallyState(t, st, savedID, store.MessageDelivered)
	before := stateOf(t, st, savedID)
	assert.JSONEq(t, `{"id":"`+savedID+`","state":"delivered","attempts":1,"reason":"",
		"from":{"kind":"worker","id":"ha-coder-1"},"to":{"kind":"boss","id":"ha-boss"},"returned_from":""}`, string(read()))
	assert.Equal(t, before, stateOf(t, st, savedID))
	assert.Equal(t, []string{savedID}, messageIDs(t, dir, th)())
	assert.Len(t, p.all(), 1)
}

func TestSendPreassignedIDConflictNeverOverwrites(t *testing.T) {
	t.Parallel()
	th, p, dir := haTeam(t)
	st := stateStore(t, dir, th)
	asSender(th, "w14:p2")
	serving(t, teamOpts(t, dir, th, workforceConfig(t)), th.fakeHerdr)
	sock := socketPath(t, dir, th.path)
	type result struct {
		body string
		err  error
	}
	ch := make(chan result, 4)
	ctx := t.Context()
	for _, body := range []string{"stop", "stop", "push", "push"} {
		go func() {
			_, err := daemon.Workforce(ctx, sock, daemon.OpSend, sendID(body))
			ch <- result{body, err}
		}()
	}
	var winners []string
	for range 4 {
		r := <-ch
		if r.err == nil {
			winners = append(winners, r.body)
		} else {
			assert.Equal(t, "message_id_conflict", refusedWith(t, r.err))
		}
	}
	require.Len(t, winners, 1)
	assert.Contains(t, p.next(t).Text, "] "+winners[0])
	eventuallyState(t, st, savedID, store.MessageDelivered)
	assert.Equal(t, winners[0], stateOf(t, st, savedID).Body)
	assert.Equal(t, []string{savedID}, messageIDs(t, dir, th)())
	assert.Len(t, p.all(), 1)
}

func TestMessageStatusOnlySenderOrSendingBoss(t *testing.T) {
	t.Parallel()
	th, _, dir := haTeam(t)
	asSender(th, "w14:p2")
	serving(t, teamOpts(t, dir, th, workforceConfig(t)), th.fakeHerdr)
	sock := socketPath(t, dir, th.path)
	_, err := daemon.Workforce(t.Context(), sock, daemon.OpSend, sendID("private"))
	require.NoError(t, err)
	read := func(id string) error {
		data, err := daemon.Workforce(t.Context(), sock, "message.status", map[string]string{"id": id})
		assert.NotContains(t, string(data), "private")
		return err
	}
	require.NoError(t, read(savedID))
	asSender(th, "w14:p1")
	require.NoError(t, read(savedID))
	th.setProcs("w14:p1", agentProc(os.Getpid(), "herdr-agentisan", "dashboard"))
	assert.Equal(t, "unknown_sender", refusedWith(t, read(savedID)))
	th.setProcs("w14:p1")
	th.setShell("w14:p2", uint32(os.Getpid()), false) //nolint:gosec // the test's pid fits
	assert.Equal(t, "unknown_sender", refusedWith(t, read(savedID)))
	asSender(th, "w2:p1")
	denied := read(savedID)
	assert.Equal(t, "message_unavailable", refusedWith(t, denied))
	assert.EqualError(t, read("01J00000000000000000000002"), denied.Error())
	asSender(th, "")
	require.Error(t, read(savedID))
	_, err = daemon.Workforce(t.Context(), sock, daemon.OpSend, sendID("spoof"))
	assert.Equal(t, "unknown_sender", refusedWith(t, err))
}

func TestSendRejectsInvalidMessageIDPresence(t *testing.T) {
	t.Parallel()
	th, _, dir := haTeam(t)
	asSender(th, "w14:p2")
	serving(t, teamOpts(t, dir, th, workforceConfig(t)), th.fakeHerdr)
	for _, id := range []any{nil, "", "bad", 42, "81J00000000000000000000001"} {
		args := sendID("stop")
		args["message_id"] = id
		_, err := daemon.Workforce(t.Context(), socketPath(t, dir, th.path), daemon.OpSend, args)
		assert.Equal(t, "bad_request", refusedWith(t, err))
	}
	assert.Empty(t, messageIDs(t, dir, th)())
	assert.Equal(t, 10*time.Second, daemon.OpBudget("message.status", nil))
}

func TestChosenIDRequiresPeerDespiteLiveWorkerHint(t *testing.T) {
	t.Parallel()
	th, _, dir := haTeam(t)
	asSender(th, "")
	serving(t, teamOpts(t, dir, th, workforceConfig(t)), th.fakeHerdr)
	sock := socketPath(t, dir, th.path)
	req := sendID("stop")
	req["worker"] = "ha-coder-1"
	_, err := daemon.Workforce(t.Context(), sock, daemon.OpSend, req)
	require.Equal(t, "unknown_sender", refusedWith(t, err))
	assert.ErrorContains(t, err, "cannot prove the caller's pane")
	assert.NotContains(t, err.Error(), "HERDR_AGENTISAN_WORKER")
	assert.Empty(t, messageIDs(t, dir, th)())

	// The same live worker hint still suffices for an ordinary send.
	delete(req, "message_id")
	delete(req, "caller_pane")
	_, err = daemon.Workforce(t.Context(), sock, daemon.OpSend, req)
	require.NoError(t, err)
}

func TestPlainSendRecordsOneSendingProjectUntilPrune(t *testing.T) {
	t.Parallel()
	th, _, dir := haTeam(t)
	st := stateStore(t, dir, th)
	serving(t, teamOpts(t, dir, th, workforceConfig(t)), th.fakeHerdr)
	data, err := daemon.Workforce(t.Context(), socketPath(t, dir, th.path), daemon.OpSend,
		workforce.SendRequest{To: "boss", Body: "done", CallerPane: "w14:p2"})
	require.NoError(t, err)
	var res workforce.SendResult
	require.NoError(t, json.Unmarshal(data, &res))
	eventuallyState(t, st, res.ID, store.MessageDelivered)
	db := paths(t, dir, th.fakeHerdr).DB
	assert.Equal(t, []string{res.ID + ":ha"}, query(t, db, "SELECT message_id || ':' || project FROM send_origins"))
	n, err := st.PruneMessages(t.Context(), time.Now().Add(15*24*time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	assert.Equal(t, []string{"0"}, query(t, db, "SELECT count(*) FROM send_origins"))
}
