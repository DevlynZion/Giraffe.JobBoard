CREATE TABLE security_event (
    id           INTEGER PRIMARY KEY,
    at           INTEGER NOT NULL,
    event        TEXT    NOT NULL CHECK (length(event) BETWEEN 1 AND 64),
    account_id   INTEGER,
    account_name TEXT,
    token_id     INTEGER,
    session_id   INTEGER,
    interface    TEXT,
    source_ip    TEXT,
    board_key    TEXT,
    details      TEXT CHECK (details IS NULL OR json_valid(details))
) STRICT;

CREATE INDEX security_event_at ON security_event (at);

CREATE TABLE revoked_credential (
    kind       TEXT    NOT NULL CHECK (kind IN ('token', 'passkey', 'enrollment', 'invitation')),
    ref        BLOB    NOT NULL CHECK (length(ref) > 0),
    revoked_at INTEGER NOT NULL,
    PRIMARY KEY (kind, ref)
) STRICT;

CREATE TABLE account_state (
    account_name TEXT    PRIMARY KEY CHECK (length(account_name) > 0),
    state        TEXT    NOT NULL CHECK (state IN ('active', 'disabled')),
    changed_at   INTEGER NOT NULL,
    reason       TEXT    NOT NULL
) STRICT;

CREATE TABLE counter_high_water (
    board_key  TEXT    NOT NULL CHECK (length(board_key) > 0),
    kind       TEXT    NOT NULL CHECK (kind IN ('ticket', 'epic')),
    high_water INTEGER NOT NULL CHECK (high_water > 0),
    PRIMARY KEY (board_key, kind)
) STRICT;
