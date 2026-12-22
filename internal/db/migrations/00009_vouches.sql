-- +goose Up
ALTER TABLE users ADD COLUMN verified_at INTEGER; -- by an admin

CREATE TABLE vouches (
    user_id    TEXT NOT NULL REFERENCES users(id), -- who is trusted
    by_id      TEXT NOT NULL REFERENCES users(id),
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, by_id),
    CHECK (user_id <> by_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX vouches_by ON vouches(by_id);

-- +goose Down
DROP TABLE vouches;
ALTER TABLE users DROP COLUMN verified_at;
