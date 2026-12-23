-- 0014: drop the tables that 0009 to 0012 added and nothing uses: the notice
-- ledger's, worker spawn's retry keys' and the board's acknowledgements'.
-- notice_payloads references notice_identities, so it goes first.
DROP TABLE notice_payloads;
DROP TABLE notice_identities;
DROP TABLE notice_counts;
DROP TABLE notice_store_counts;
DROP TABLE spawn_request_workers;
DROP TABLE spawn_requests;
DROP TABLE board_acks;
DROP TABLE board_held_acks;
