-- +goose Up
CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

-- Transactional outbox. Each consumer has a cursor; new events are fanned out
-- into deliveries, which are retried until they succeed or give up.
CREATE TABLE events (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    type       TEXT NOT NULL,
    repo_id    TEXT,
    actor_id   TEXT,
    payload    TEXT NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE event_cursors (
    consumer TEXT PRIMARY KEY,
    event_id INTEGER NOT NULL
) STRICT;

CREATE TABLE event_deliveries (
    event_id   INTEGER NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    consumer   TEXT NOT NULL,
    attempts   INTEGER NOT NULL DEFAULT 0,
    next_at    INTEGER NOT NULL,
    dead       INTEGER NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (consumer, event_id)
) STRICT;
CREATE INDEX event_deliveries_event ON event_deliveries(event_id);

-- +goose Down
DROP TABLE event_deliveries;
DROP TABLE event_cursors;
DROP TABLE events;
DROP TABLE settings;
