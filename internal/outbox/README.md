# Recovery after a publish

SQLite owns the message and its eligibility. Keep reading the oldest eligible row on a timer, including when the stream is empty or the server cannot start. A publish, a consumer acknowledgement and a mailbox receipt are three different things. The prototype provides no scheduler or production tables.

## Relay owner

1. Open the private broker. On startup, after reopening it and periodically, run `Reconcile` before draining the relay. Serialize these operations. Keep a failed pass visible and retry from the beginning. Progress from previous pages survives.
2. The scanner checks each published receipt against the stream creation time, sequence and complete original event. A replacement, rollback, reused position or missing event returns the original intent to the relay with its stable ID. Unavailable storage returns an error. Pending and parked rows retain their budgets. Only `Restart` releases parked rows.
3. Drain due rows and check again. A duplicate answer can point at a deleted event until the two-minute duplicate window expires. Reconciliation delays that retry. A successful scan describes a point in time. Continue polling even after a clean pass.
4. Reconciliation prunes published rows 24 hours after their first confirmed mark. Replays do not extend this window. `Sweep.Expired` counts expired receipts across restarts. It warns of possible missing history, even if the broker still holds some of those events. `Repair` can recreate missing intents from pending source pages. A source row alone cannot reconstruct all historical events.

## Downstream readers

Use a separate durable name per downstream purpose. When the cursor is missing, the reader starts at the earliest retained event. Replace a stale cursor with a fresh durable and reconcile from SQLite before trusting the projection. Applying an effect and recording its event ID must be atomic. Publication order can change, and even a confirmed acknowledgement can replay after a crash.

Recovery requires the broker, relay and readers to make progress within retention. Track scan errors, outstanding due and parked rows, and expired history separately. After a gap, rebuild current state from SQLite. Report missing historical effects explicitly if no authoritative source remains. No exact historical replay is promised beyond retention.
