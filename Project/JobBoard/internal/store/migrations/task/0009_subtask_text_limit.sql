CREATE TABLE subtask_new (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    ticket_id  INTEGER NOT NULL REFERENCES ticket (id) ON DELETE CASCADE,
    text       TEXT    NOT NULL CHECK (length(text) BETWEEN 1 AND 500),
    done       INTEGER NOT NULL DEFAULT 0 CHECK (done IN (0, 1)),
    position   TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    created_by INTEGER REFERENCES account (id),
    updated_at INTEGER NOT NULL,
    updated_by INTEGER REFERENCES account (id)
) STRICT;

INSERT INTO sqlite_sequence (name, seq)
SELECT 'subtask_new', seq FROM sqlite_sequence WHERE name = 'subtask';

INSERT INTO subtask_new (id, ticket_id, text, done, position, created_at, created_by, updated_at, updated_by)
SELECT id, ticket_id, text, done, position, created_at, created_by, updated_at, updated_by FROM subtask;

DROP TABLE subtask;

ALTER TABLE subtask_new RENAME TO subtask;

CREATE INDEX subtask_ticket ON subtask (ticket_id);
