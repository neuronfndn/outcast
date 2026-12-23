-- +goose Up
-- The opposite of a vouch. Only who said it and the people who vouch for them
-- get to see it, so that a crowd of new accounts cannot shame anyone.
CREATE TABLE distrusts (
    user_id    TEXT NOT NULL REFERENCES users(id), -- who is not trusted
    by_id      TEXT NOT NULL REFERENCES users(id),
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, by_id),
    CHECK (user_id <> by_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX distrusts_by ON distrusts(by_id);

-- +goose Down
DROP TABLE distrusts;
