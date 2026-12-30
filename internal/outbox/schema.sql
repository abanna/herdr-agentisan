-- Prototype only. Apply alongside the test application's business tables.
CREATE TABLE outbox (
    id TEXT PRIMARY KEY,
    subject TEXT NOT NULL,
    data BLOB NOT NULL,
    parent TEXT NOT NULL,
    created INTEGER NOT NULL,
    due INTEGER NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 5),
    published INTEGER,
    parked INTEGER,
    CHECK (published IS NULL OR parked IS NULL)
) STRICT;
CREATE INDEX due_outbox ON outbox(due, id) WHERE published IS NULL AND parked IS NULL;
CREATE TABLE failures (
    event TEXT NOT NULL,
    sequence TEXT NOT NULL,
    failed INTEGER NOT NULL,
    PRIMARY KEY(event, sequence)
) STRICT;
