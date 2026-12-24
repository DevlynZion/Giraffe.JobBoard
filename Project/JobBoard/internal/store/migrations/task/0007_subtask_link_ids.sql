CREATE TABLE subtask_new (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    ticket_id  INTEGER NOT NULL REFERENCES ticket (id) ON DELETE CASCADE,
    text       TEXT    NOT NULL CHECK (length(text) BETWEEN 1 AND 200),
    done       INTEGER NOT NULL DEFAULT 0 CHECK (done IN (0, 1)),
    position   TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    created_by INTEGER REFERENCES account (id),
    updated_at INTEGER NOT NULL,
    updated_by INTEGER REFERENCES account (id)
) STRICT;

INSERT INTO subtask_new (id, ticket_id, text, done, position, created_at, created_by, updated_at, updated_by)
SELECT id, ticket_id, text, done, position, created_at, created_by, updated_at, updated_by FROM subtask;

DROP TABLE subtask;

ALTER TABLE subtask_new RENAME TO subtask;

CREATE INDEX subtask_ticket ON subtask (ticket_id);

CREATE TABLE ticket_link_new (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    ticket_id       INTEGER NOT NULL REFERENCES ticket (id) ON DELETE CASCADE,
    kind            TEXT    NOT NULL CHECK (kind IN ('pr', 'branch', 'issue', 'url')),
    value           TEXT    NOT NULL,
    pull_request_id INTEGER REFERENCES pull_request (id),
    created_at      INTEGER NOT NULL,
    created_by      INTEGER REFERENCES account (id),
    UNIQUE (ticket_id, kind, value),
    CHECK (kind = 'pr' OR pull_request_id IS NULL),
    CHECK (kind = 'branch' OR lower(value) GLOB 'http://?*' OR lower(value) GLOB 'https://?*')
) STRICT;

INSERT INTO ticket_link_new (id, ticket_id, kind, value, pull_request_id, created_at, created_by)
SELECT id, ticket_id, kind, value, pull_request_id, created_at, created_by FROM ticket_link;

DROP TABLE ticket_link;

ALTER TABLE ticket_link_new RENAME TO ticket_link;
