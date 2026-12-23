-- The sender's team at enqueue. messages.project belongs to the recipient.
-- Older messages have no recorded team. Never infer one on upgrade.
CREATE TABLE send_origins (
    message_id TEXT PRIMARY KEY REFERENCES messages (id) ON DELETE CASCADE,
    project    TEXT NOT NULL CHECK (project <> '')
) STRICT;
