CREATE TABLE instance (
    id                  INTEGER PRIMARY KEY CHECK (id = 1),
    instance_uid        TEXT    NOT NULL,
    name                TEXT    NOT NULL,
    profile             TEXT    NOT NULL CHECK (profile IN ('solo', 'team')),
    epoch               INTEGER NOT NULL DEFAULT 1 CHECK (epoch >= 1),
    clock_itime         INTEGER NOT NULL DEFAULT 0 CHECK (clock_itime >= 0),
    clock_saved_at      INTEGER NOT NULL,
    grace_until_itime   INTEGER NOT NULL DEFAULT 0,
    maintenance         INTEGER NOT NULL DEFAULT 0 CHECK (maintenance IN (0, 1)),
    bootstrap_code_hash BLOB,
    bootstrap_used_at   INTEGER,
    created_at          INTEGER NOT NULL
) STRICT;

CREATE TABLE ai_product (
    id           INTEGER PRIMARY KEY,
    product_key  TEXT    NOT NULL UNIQUE,
    display_name TEXT    NOT NULL,
    detect       TEXT,
    source       TEXT    NOT NULL CHECK (source IN ('builtin', 'custom')),
    state        TEXT    NOT NULL DEFAULT 'current' CHECK (state IN ('current', 'retired')),
    updated_at   INTEGER NOT NULL,
    updated_by   INTEGER REFERENCES account (id)
) STRICT;

CREATE TABLE ai_model (
    id           INTEGER PRIMARY KEY,
    product_id   INTEGER NOT NULL REFERENCES ai_product (id),
    model_key    TEXT    NOT NULL,
    display_name TEXT    NOT NULL,
    source       TEXT    NOT NULL CHECK (source IN ('builtin', 'custom')),
    state        TEXT    NOT NULL DEFAULT 'current' CHECK (state IN ('current', 'retired')),
    updated_at   INTEGER NOT NULL,
    updated_by   INTEGER REFERENCES account (id),
    UNIQUE (product_id, model_key)
) STRICT;

CREATE TABLE account (
    id                INTEGER PRIMARY KEY,
    name              TEXT    NOT NULL UNIQUE,
    name_skeleton     TEXT    NOT NULL UNIQUE,
    display_name      TEXT,
    kind              TEXT    NOT NULL CHECK (kind IN ('human', 'agent')),
    agent_product_id  INTEGER REFERENCES ai_product (id),
    state             TEXT    NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'disabled')),
    disabled_at       INTEGER,
    disabled_by       INTEGER REFERENCES account (id),
    disabled_reason   TEXT,
    last_active_itime INTEGER,
    last_active_at    INTEGER,
    enrolled_via      INTEGER REFERENCES enrollment_credential (id),
    invited_via       INTEGER REFERENCES invitation (id) ON DELETE SET NULL,
    created_at        INTEGER NOT NULL,
    created_by        INTEGER REFERENCES account (id),
    CHECK (kind = 'agent' OR (agent_product_id IS NULL AND enrolled_via IS NULL)),
    CHECK (kind = 'human' OR invited_via IS NULL)
) STRICT;

CREATE INDEX account_idle ON account (kind, state, last_active_itime);

CREATE TABLE passkey (
    id            INTEGER PRIMARY KEY,
    account_id    INTEGER NOT NULL REFERENCES account (id),
    credential_id BLOB    NOT NULL UNIQUE,
    public_key    BLOB    NOT NULL,
    sign_count    INTEGER NOT NULL DEFAULT 0 CHECK (sign_count >= 0),
    name          TEXT    NOT NULL,
    created_at    INTEGER NOT NULL,
    last_used_at  INTEGER,
    revoked_at    INTEGER,
    revoked_by    INTEGER REFERENCES account (id)
) STRICT;

CREATE TABLE api_token (
    id                  INTEGER PRIMARY KEY,
    account_id          INTEGER NOT NULL REFERENCES account (id),
    token_hash          BLOB    NOT NULL UNIQUE,
    hint                TEXT    NOT NULL,
    label               TEXT,
    created_at          INTEGER NOT NULL,
    created_by          INTEGER REFERENCES account (id),
    expires_at          INTEGER,
    revoked_at          INTEGER,
    revoked_by          INTEGER REFERENCES account (id),
    last_used_at        INTEGER,
    last_client_version TEXT
) STRICT;

CREATE TABLE web_session (
    id             INTEGER PRIMARY KEY,
    account_id     INTEGER NOT NULL REFERENCES account (id),
    session_hash   BLOB    NOT NULL UNIQUE,
    epoch          INTEGER NOT NULL,
    created_at     INTEGER NOT NULL,
    expires_at     INTEGER NOT NULL,
    last_seen_at   INTEGER,
    revoked_at     INTEGER,
    last_reauth_at INTEGER,
    source_ip      TEXT,
    user_agent     TEXT
) STRICT;

CREATE TABLE invitation (
    id                 INTEGER PRIMARY KEY,
    kind               TEXT    NOT NULL CHECK (kind IN ('invite', 'recovery')),
    code_hash          BLOB    NOT NULL UNIQUE,
    suggested_name     TEXT,
    account_id         INTEGER REFERENCES account (id),
    created_at         INTEGER NOT NULL,
    created_by         INTEGER REFERENCES account (id),
    expires_at         INTEGER NOT NULL,
    used_at            INTEGER,
    used_by_account_id INTEGER REFERENCES account (id),
    revoked_at         INTEGER,
    revoked_by         INTEGER REFERENCES account (id),
    CHECK ((kind = 'recovery') = (account_id IS NOT NULL))
) STRICT;

CREATE TABLE cli_signin (
    id                  INTEGER PRIMARY KEY,
    public_id           TEXT    NOT NULL UNIQUE,
    poll_secret_hash    BLOB    NOT NULL,
    user_code           TEXT    NOT NULL,
    client_label        TEXT,
    status              TEXT    NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected', 'collected', 'expired')),
    created_at          INTEGER NOT NULL,
    expires_at          INTEGER NOT NULL,
    approved_by         INTEGER REFERENCES account (id),
    approved_session_id INTEGER REFERENCES web_session (id) ON DELETE SET NULL,
    token_id            INTEGER REFERENCES api_token (id)
) STRICT;

CREATE TABLE enrollment_credential (
    id          INTEGER PRIMARY KEY,
    board_id    INTEGER NOT NULL REFERENCES board (id),
    secret_hash BLOB    NOT NULL UNIQUE,
    created_at  INTEGER NOT NULL,
    created_by  INTEGER REFERENCES account (id),
    expires_at  INTEGER NOT NULL,
    max_uses    INTEGER NOT NULL DEFAULT 50 CHECK (max_uses >= 1),
    use_count   INTEGER NOT NULL DEFAULT 0 CHECK (use_count >= 0),
    revoked_at  INTEGER,
    revoked_by  INTEGER REFERENCES account (id),
    CHECK (use_count <= max_uses)
) STRICT;

CREATE TABLE worktree (
    id           INTEGER PRIMARY KEY,
    worktree_uid TEXT    NOT NULL UNIQUE,
    account_id   INTEGER NOT NULL UNIQUE REFERENCES account (id),
    board_id     INTEGER NOT NULL REFERENCES board (id),
    folder_name  TEXT,
    enrolled_at  INTEGER NOT NULL
) STRICT;

CREATE TABLE step_up (
    id                     INTEGER PRIMARY KEY,
    public_id              TEXT    NOT NULL UNIQUE,
    requested_by           INTEGER NOT NULL REFERENCES account (id),
    requested_via_token_id INTEGER REFERENCES api_token (id),
    action                 TEXT    NOT NULL,
    params                 TEXT    NOT NULL,
    description            TEXT    NOT NULL,
    status                 TEXT    NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected', 'used', 'expired')),
    epoch                  INTEGER NOT NULL,
    created_at             INTEGER NOT NULL,
    expires_at             INTEGER NOT NULL,
    decided_at             INTEGER,
    decided_session_id     INTEGER REFERENCES web_session (id) ON DELETE SET NULL,
    used_at                INTEGER
) STRICT;

CREATE TABLE board (
    id                 INTEGER PRIMARY KEY,
    key                TEXT    NOT NULL UNIQUE CHECK (key NOT GLOB '*[^A-Z]*' AND length(key) BETWEEN 2 AND 6),
    name               TEXT    NOT NULL,
    default_branch     TEXT    NOT NULL DEFAULT 'main',
    repo_host          TEXT,
    repo_owner         TEXT,
    repo_name          TEXT,
    repo_github_id     INTEGER,
    next_ticket_number INTEGER NOT NULL DEFAULT 1 CHECK (next_ticket_number >= 1),
    next_epic_number   INTEGER NOT NULL DEFAULT 1 CHECK (next_epic_number >= 1),
    event_seq          INTEGER NOT NULL DEFAULT 0 CHECK (event_seq >= 0),
    last_pr_sync_at    INTEGER,
    archived_at        INTEGER,
    archived_by        INTEGER REFERENCES account (id),
    deleted_at         INTEGER,
    deleted_by         INTEGER REFERENCES account (id),
    created_at         INTEGER NOT NULL,
    created_by         INTEGER REFERENCES account (id),
    updated_at         INTEGER NOT NULL,
    updated_by         INTEGER REFERENCES account (id)
) STRICT;

CREATE TABLE instance_setting (
    key        TEXT    PRIMARY KEY,
    value      TEXT    NOT NULL,
    updated_at INTEGER NOT NULL,
    updated_by INTEGER REFERENCES account (id)
) STRICT;

CREATE TABLE board_setting (
    board_id   INTEGER NOT NULL REFERENCES board (id),
    key        TEXT    NOT NULL,
    value      TEXT    NOT NULL,
    updated_at INTEGER NOT NULL,
    updated_by INTEGER REFERENCES account (id),
    PRIMARY KEY (board_id, key)
) STRICT;

CREATE TABLE board_member (
    board_id   INTEGER NOT NULL REFERENCES board (id),
    account_id INTEGER NOT NULL REFERENCES account (id),
    triage     INTEGER NOT NULL DEFAULT 0 CHECK (triage IN (0, 1)),
    added_at   INTEGER NOT NULL,
    added_by   INTEGER REFERENCES account (id),
    PRIMARY KEY (board_id, account_id)
) STRICT;

CREATE TABLE text_blob (
    hash       BLOB    PRIMARY KEY CHECK (length(hash) = 32),
    content    TEXT    NOT NULL CHECK (length(CAST(content AS BLOB)) <= 65536),
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE clearout (
    id                INTEGER PRIMARY KEY,
    board_id          INTEGER NOT NULL REFERENCES board (id),
    closed_before_at  INTEGER,
    step_up_id        INTEGER REFERENCES step_up (id) ON DELETE SET NULL,
    backup_id         INTEGER REFERENCES backup (id) ON DELETE SET NULL,
    ticket_count      INTEGER NOT NULL CHECK (ticket_count >= 0),
    epic_count        INTEGER NOT NULL CHECK (epic_count >= 0),
    created_at        INTEGER NOT NULL,
    created_by        INTEGER REFERENCES account (id),
    purge_after_itime INTEGER NOT NULL,
    undone_at         INTEGER,
    undone_by         INTEGER REFERENCES account (id),
    purged_at         INTEGER
) STRICT;

CREATE TABLE epic (
    id               INTEGER PRIMARY KEY,
    board_id         INTEGER NOT NULL REFERENCES board (id),
    number           INTEGER NOT NULL CHECK (number >= 1),
    title            TEXT    NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    description_blob BLOB    REFERENCES text_blob (hash),
    colour           TEXT,
    branch           TEXT,
    base_branch      TEXT,
    merge_ticket_id  INTEGER UNIQUE REFERENCES ticket (id) ON DELETE SET NULL,
    state            TEXT    NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'closed')),
    revision         INTEGER NOT NULL DEFAULT 1 CHECK (revision >= 1),
    closed_at        INTEGER,
    closed_by        INTEGER REFERENCES account (id),
    clearout_id      INTEGER REFERENCES clearout (id),
    created_at       INTEGER NOT NULL,
    created_by       INTEGER REFERENCES account (id),
    updated_at       INTEGER NOT NULL,
    updated_by       INTEGER REFERENCES account (id),
    UNIQUE (board_id, number)
) STRICT;

CREATE TABLE ticket (
    id                  INTEGER PRIMARY KEY,
    board_id            INTEGER NOT NULL REFERENCES board (id),
    number              INTEGER NOT NULL CHECK (number >= 1),
    title               TEXT    NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    description_blob    BLOB    REFERENCES text_blob (hash),
    stage               TEXT    NOT NULL DEFAULT 'backlog' CHECK (stage IN ('backlog', 'ready', 'in_progress', 'review', 'done')),
    closed              INTEGER NOT NULL DEFAULT 0 CHECK (closed IN (0, 1)),
    close_reason        TEXT,
    priority            INTEGER NOT NULL DEFAULT 2 CHECK (priority BETWEEN 0 AND 3),
    rank                TEXT    NOT NULL,
    assignee_id         INTEGER REFERENCES account (id),
    author_id           INTEGER REFERENCES account (id),
    epic_id             INTEGER REFERENCES epic (id),
    is_merge_ticket     INTEGER NOT NULL DEFAULT 0 CHECK (is_merge_ticket IN (0, 1)),
    branch              TEXT,
    base_branch         TEXT,
    base_branch_source  TEXT    NOT NULL DEFAULT 'board' CHECK (base_branch_source IN ('board', 'epic', 'manual')),
    ai_product_id       INTEGER REFERENCES ai_product (id),
    ai_model_id         INTEGER REFERENCES ai_model (id),
    review_entered_at   INTEGER,
    agent_approved_at   INTEGER,
    agent_approved_by   INTEGER REFERENCES account (id),
    unfinished_blockers INTEGER NOT NULL DEFAULT 0 CHECK (unfinished_blockers >= 0),
    attention           INTEGER NOT NULL DEFAULT 0 CHECK (attention IN (0, 1)),
    attention_reason    TEXT,
    approved_at         INTEGER,
    approved_by         INTEGER REFERENCES account (id),
    revision            INTEGER NOT NULL DEFAULT 1 CHECK (revision >= 1),
    done_at             INTEGER,
    done_itime          INTEGER,
    closed_at           INTEGER,
    closed_by           INTEGER REFERENCES account (id),
    clearout_id         INTEGER REFERENCES clearout (id),
    created_at          INTEGER NOT NULL,
    created_by          INTEGER REFERENCES account (id),
    updated_at          INTEGER NOT NULL,
    updated_by          INTEGER REFERENCES account (id),
    UNIQUE (board_id, number)
) STRICT;

CREATE INDEX ticket_next ON ticket (board_id, priority, rank, created_at)
    WHERE stage = 'ready' AND closed = 0 AND unfinished_blockers = 0 AND clearout_id IS NULL;

CREATE INDEX ticket_board ON ticket (board_id, stage, priority, rank, created_at)
    WHERE closed = 0 AND clearout_id IS NULL;

CREATE INDEX ticket_done ON ticket (done_itime) WHERE stage = 'done' AND closed = 0;

CREATE INDEX ticket_closed ON ticket (board_id, closed_at) WHERE closed = 1;

CREATE INDEX ticket_epic ON ticket (epic_id, stage, closed) WHERE epic_id IS NOT NULL;

CREATE INDEX ticket_review ON ticket (board_id, priority, review_entered_at)
    WHERE stage = 'review' AND closed = 0 AND clearout_id IS NULL;

CREATE TABLE label (
    id         INTEGER PRIMARY KEY,
    board_id   INTEGER NOT NULL REFERENCES board (id),
    name       TEXT    NOT NULL COLLATE NOCASE,
    created_at INTEGER NOT NULL,
    created_by INTEGER REFERENCES account (id),
    UNIQUE (board_id, name)
) STRICT;

CREATE TABLE ticket_label (
    ticket_id INTEGER NOT NULL REFERENCES ticket (id) ON DELETE CASCADE,
    label_id  INTEGER NOT NULL REFERENCES label (id) ON DELETE CASCADE,
    added_at  INTEGER NOT NULL,
    added_by  INTEGER REFERENCES account (id),
    PRIMARY KEY (ticket_id, label_id)
) STRICT;

CREATE TABLE subtask (
    id         INTEGER PRIMARY KEY,
    ticket_id  INTEGER NOT NULL REFERENCES ticket (id) ON DELETE CASCADE,
    text       TEXT    NOT NULL CHECK (length(text) BETWEEN 1 AND 200),
    done       INTEGER NOT NULL DEFAULT 0 CHECK (done IN (0, 1)),
    position   TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    created_by INTEGER REFERENCES account (id),
    updated_at INTEGER NOT NULL,
    updated_by INTEGER REFERENCES account (id)
) STRICT;

CREATE TABLE pull_request (
    id                INTEGER PRIMARY KEY,
    repo_github_id    INTEGER NOT NULL,
    number            INTEGER NOT NULL CHECK (number >= 1),
    url               TEXT    NOT NULL,
    state             TEXT    NOT NULL CHECK (state IN ('open', 'closed', 'merged')),
    draft             INTEGER NOT NULL DEFAULT 0 CHECK (draft IN (0, 1)),
    review_decision   TEXT,
    checks_status     TEXT    NOT NULL DEFAULT 'none' CHECK (checks_status IN ('pending', 'success', 'failure', 'none')),
    head_ref          TEXT,
    base_ref          TEXT,
    head_from_fork    INTEGER NOT NULL DEFAULT 0 CHECK (head_from_fork IN (0, 1)),
    github_updated_at INTEGER,
    synced_at         INTEGER,
    etag              TEXT,
    last_error        TEXT,
    retry_after_at    INTEGER,
    UNIQUE (repo_github_id, number)
) STRICT;

CREATE TABLE ticket_link (
    id              INTEGER PRIMARY KEY,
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

CREATE TABLE comment (
    id               INTEGER PRIMARY KEY,
    ticket_id        INTEGER NOT NULL REFERENCES ticket (id) ON DELETE CASCADE,
    account_id       INTEGER NOT NULL REFERENCES account (id),
    body_blob        BLOB    NOT NULL REFERENCES text_blob (hash),
    revision         INTEGER NOT NULL DEFAULT 1 CHECK (revision >= 1),
    created_at       INTEGER NOT NULL,
    edited_at        INTEGER,
    removed_at       INTEGER,
    removed_by       INTEGER REFERENCES account (id),
    redacted_at      INTEGER,
    redacted_by      INTEGER REFERENCES account (id),
    redaction_reason TEXT
) STRICT;

CREATE INDEX comment_ticket ON comment (ticket_id, created_at);

CREATE TABLE dependency (
    ticket_id  INTEGER NOT NULL REFERENCES ticket (id) ON DELETE CASCADE,
    blocker_id INTEGER NOT NULL REFERENCES ticket (id) ON DELETE CASCADE,
    board_id   INTEGER NOT NULL REFERENCES board (id),
    automatic  INTEGER NOT NULL DEFAULT 0 CHECK (automatic IN (0, 1)),
    created_at INTEGER NOT NULL,
    created_by INTEGER REFERENCES account (id),
    PRIMARY KEY (ticket_id, blocker_id),
    CHECK (ticket_id <> blocker_id)
) STRICT;

CREATE INDEX dependency_blocker ON dependency (blocker_id);

CREATE TABLE agent_session (
    id                 INTEGER PRIMARY KEY,
    public_id          TEXT    NOT NULL UNIQUE,
    account_id         INTEGER NOT NULL REFERENCES account (id),
    ticket_id          INTEGER NOT NULL REFERENCES ticket (id) ON DELETE CASCADE,
    kind               TEXT    NOT NULL CHECK (kind IN ('claim', 'review')),
    process_id         INTEGER,
    process_started_at INTEGER,
    started_at         INTEGER NOT NULL,
    ended_at           INTEGER,
    end_reason         TEXT    CHECK (end_reason IN ('released', 'review', 'done', 'approved', 'changes_requested', 'stale', 'taken_over', 'session_ended', 'epoch')),
    CHECK ((ended_at IS NULL) = (end_reason IS NULL))
) STRICT;

CREATE TABLE claim (
    ticket_id        INTEGER PRIMARY KEY REFERENCES ticket (id) ON DELETE CASCADE,
    board_id         INTEGER NOT NULL REFERENCES board (id),
    account_id       INTEGER NOT NULL REFERENCES account (id),
    kind             TEXT    NOT NULL CHECK (kind IN ('claim', 'review_hold')),
    agent_session_id INTEGER REFERENCES agent_session (id) ON DELETE SET NULL,
    epoch            INTEGER NOT NULL,
    claimed_at       INTEGER NOT NULL,
    last_seen_itime  INTEGER,
    last_seen_at     INTEGER,
    taken_over_from  INTEGER REFERENCES account (id)
) STRICT;

CREATE INDEX claim_holder ON claim (account_id, board_id, kind);

CREATE INDEX claim_stale ON claim (last_seen_itime)
    WHERE kind = 'claim' AND last_seen_itime IS NOT NULL;

CREATE TABLE review_claim (
    ticket_id        INTEGER PRIMARY KEY REFERENCES ticket (id) ON DELETE CASCADE,
    board_id         INTEGER NOT NULL REFERENCES board (id),
    account_id       INTEGER NOT NULL REFERENCES account (id),
    agent_session_id INTEGER REFERENCES agent_session (id) ON DELETE SET NULL,
    epoch            INTEGER NOT NULL,
    claimed_at       INTEGER NOT NULL,
    last_seen_itime  INTEGER,
    last_seen_at     INTEGER
) STRICT;

CREATE INDEX review_claim_stale ON review_claim (last_seen_itime);

CREATE INDEX review_claim_holder ON review_claim (account_id, board_id);

CREATE TABLE activity (
    id          INTEGER PRIMARY KEY,
    board_id    INTEGER REFERENCES board (id),
    ticket_id   INTEGER REFERENCES ticket (id) ON DELETE CASCADE,
    epic_id     INTEGER REFERENCES epic (id) ON DELETE SET NULL,
    at          INTEGER NOT NULL,
    actor_id    INTEGER REFERENCES account (id),
    interface   TEXT    NOT NULL CHECK (interface IN ('cli', 'tui', 'web', 'api', 'helper', 'system')),
    token_id    INTEGER REFERENCES api_token (id),
    session_id  INTEGER REFERENCES web_session (id) ON DELETE SET NULL,
    action      TEXT    NOT NULL,
    field       TEXT,
    old_value   TEXT,
    new_value   TEXT,
    message     TEXT,
    redacted_at INTEGER,
    redacted_by INTEGER REFERENCES account (id)
) STRICT;

CREATE INDEX activity_ticket ON activity (ticket_id, id);

CREATE INDEX activity_board ON activity (board_id, id);

CREATE TABLE board_event (
    board_id  INTEGER NOT NULL REFERENCES board (id),
    seq       INTEGER NOT NULL CHECK (seq >= 1),
    at        INTEGER NOT NULL,
    entity    TEXT    NOT NULL CHECK (entity IN ('ticket', 'epic', 'board', 'comment', 'claim', 'pull_request')),
    entity_id INTEGER NOT NULL,
    change    TEXT    NOT NULL,
    PRIMARY KEY (board_id, seq)
) STRICT;

CREATE TABLE idempotency_key (
    account_id   INTEGER NOT NULL REFERENCES account (id),
    request_key  TEXT    NOT NULL,
    request_hash BLOB    NOT NULL,
    status       INTEGER NOT NULL,
    response     TEXT    NOT NULL,
    created_at   INTEGER NOT NULL,
    PRIMARY KEY (account_id, request_key)
) STRICT;

CREATE TABLE github_state (
    id                     INTEGER PRIMARY KEY CHECK (id = 1),
    rate_limit             INTEGER,
    rate_remaining         INTEGER,
    rate_reset_at          INTEGER,
    last_scheduled_sync_at INTEGER,
    gateway_cursor         TEXT
) STRICT;

CREATE TABLE backup (
    id             INTEGER PRIMARY KEY,
    kind           TEXT    NOT NULL CHECK (kind IN ('scheduled', 'pre_clearout', 'pre_upgrade', 'manual')),
    path           TEXT    NOT NULL,
    started_at     INTEGER NOT NULL,
    finished_at    INTEGER,
    size_bytes     INTEGER,
    sha256         BLOB,
    schema_version INTEGER NOT NULL,
    epoch          INTEGER NOT NULL,
    error          TEXT
) STRICT;

CREATE TRIGGER board_key_immutable
BEFORE UPDATE OF key ON board
WHEN NEW.key IS NOT OLD.key AND OLD.next_ticket_number > 1
BEGIN
    SELECT RAISE(ABORT, 'board key cannot change once the board has had a ticket');
END;

CREATE TRIGGER account_kind_immutable
BEFORE UPDATE OF kind ON account
WHEN NEW.kind IS NOT OLD.kind
BEGIN
    SELECT RAISE(ABORT, 'account kind cannot change');
END;

CREATE TRIGGER passkey_human_insert
BEFORE INSERT ON passkey
WHEN (SELECT kind FROM account WHERE id = NEW.account_id) IS NOT 'human'
BEGIN
    SELECT RAISE(ABORT, 'passkeys belong to human accounts only');
END;

CREATE TRIGGER passkey_human_update
BEFORE UPDATE OF account_id ON passkey
WHEN (SELECT kind FROM account WHERE id = NEW.account_id) IS NOT 'human'
BEGIN
    SELECT RAISE(ABORT, 'passkeys belong to human accounts only');
END;

CREATE TRIGGER web_session_human_insert
BEFORE INSERT ON web_session
WHEN (SELECT kind FROM account WHERE id = NEW.account_id) IS NOT 'human'
BEGIN
    SELECT RAISE(ABORT, 'web sessions belong to human accounts only');
END;

CREATE TRIGGER web_session_human_update
BEFORE UPDATE OF account_id ON web_session
WHEN (SELECT kind FROM account WHERE id = NEW.account_id) IS NOT 'human'
BEGIN
    SELECT RAISE(ABORT, 'web sessions belong to human accounts only');
END;

CREATE TRIGGER ticket_epic_same_board_insert
BEFORE INSERT ON ticket
WHEN NEW.epic_id IS NOT NULL
    AND (SELECT board_id FROM epic WHERE id = NEW.epic_id) IS NOT NEW.board_id
BEGIN
    SELECT RAISE(ABORT, 'ticket epic must be on the same board');
END;

CREATE TRIGGER ticket_epic_same_board_update
BEFORE UPDATE OF epic_id, board_id ON ticket
WHEN NEW.epic_id IS NOT NULL
    AND (SELECT board_id FROM epic WHERE id = NEW.epic_id) IS NOT NEW.board_id
BEGIN
    SELECT RAISE(ABORT, 'ticket epic must be on the same board');
END;

CREATE TRIGGER ticket_model_of_product_insert
BEFORE INSERT ON ticket
WHEN NEW.ai_model_id IS NOT NULL
    AND (SELECT product_id FROM ai_model WHERE id = NEW.ai_model_id) IS NOT NEW.ai_product_id
BEGIN
    SELECT RAISE(ABORT, 'ticket AI model must belong to its AI product');
END;

CREATE TRIGGER ticket_model_of_product_update
BEFORE UPDATE OF ai_model_id, ai_product_id ON ticket
WHEN NEW.ai_model_id IS NOT NULL
    AND (SELECT product_id FROM ai_model WHERE id = NEW.ai_model_id) IS NOT NEW.ai_product_id
BEGIN
    SELECT RAISE(ABORT, 'ticket AI model must belong to its AI product');
END;

CREATE TRIGGER dependency_same_board_insert
BEFORE INSERT ON dependency
WHEN (SELECT board_id FROM ticket WHERE id = NEW.ticket_id) IS NOT NEW.board_id
    OR (SELECT board_id FROM ticket WHERE id = NEW.blocker_id) IS NOT NEW.board_id
BEGIN
    SELECT RAISE(ABORT, 'dependency tickets must be on the dependency board');
END;

CREATE TRIGGER dependency_same_board_update
BEFORE UPDATE OF ticket_id, blocker_id, board_id ON dependency
WHEN (SELECT board_id FROM ticket WHERE id = NEW.ticket_id) IS NOT NEW.board_id
    OR (SELECT board_id FROM ticket WHERE id = NEW.blocker_id) IS NOT NEW.board_id
BEGIN
    SELECT RAISE(ABORT, 'dependency tickets must be on the dependency board');
END;

CREATE TRIGGER activity_append_only
BEFORE UPDATE ON activity
WHEN NOT (
    NEW.id IS OLD.id
    AND NEW.board_id IS OLD.board_id
    AND NEW.ticket_id IS OLD.ticket_id
    AND (NEW.epic_id IS OLD.epic_id OR NEW.epic_id IS NULL)
    AND NEW.at IS OLD.at
    AND NEW.actor_id IS OLD.actor_id
    AND NEW.interface IS OLD.interface
    AND NEW.token_id IS OLD.token_id
    AND (NEW.session_id IS OLD.session_id OR NEW.session_id IS NULL)
    AND NEW.action IS OLD.action
    AND NEW.field IS OLD.field
    AND (
        (
            NEW.old_value IS OLD.old_value
            AND NEW.new_value IS OLD.new_value
            AND NEW.message IS OLD.message
            AND NEW.redacted_at IS OLD.redacted_at
            AND NEW.redacted_by IS OLD.redacted_by
        )
        OR (OLD.redacted_at IS NULL AND NEW.redacted_at IS NOT NULL)
    )
)
BEGIN
    SELECT RAISE(ABORT, 'activity is append-only: only redaction may change a row');
END;

CREATE VIRTUAL TABLE ticket_fts USING fts5 (
    title,
    description,
    comments,
    content = '',
    contentless_delete = 1,
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE TRIGGER ticket_fts_ticket_insert
AFTER INSERT ON ticket
BEGIN
    INSERT INTO ticket_fts (rowid, title, description, comments)
    SELECT t.id,
           t.title,
           (SELECT b.content FROM text_blob AS b WHERE b.hash = t.description_blob),
           (SELECT group_concat(b.content, char(10))
              FROM comment AS c JOIN text_blob AS b ON b.hash = c.body_blob
             WHERE c.ticket_id = t.id AND c.removed_at IS NULL AND c.redacted_at IS NULL)
      FROM ticket AS t
     WHERE t.id = NEW.id;
END;

CREATE TRIGGER ticket_fts_ticket_update
AFTER UPDATE OF title, description_blob ON ticket
BEGIN
    DELETE FROM ticket_fts WHERE rowid = OLD.id;
    INSERT INTO ticket_fts (rowid, title, description, comments)
    SELECT t.id,
           t.title,
           (SELECT b.content FROM text_blob AS b WHERE b.hash = t.description_blob),
           (SELECT group_concat(b.content, char(10))
              FROM comment AS c JOIN text_blob AS b ON b.hash = c.body_blob
             WHERE c.ticket_id = t.id AND c.removed_at IS NULL AND c.redacted_at IS NULL)
      FROM ticket AS t
     WHERE t.id = NEW.id;
END;

CREATE TRIGGER ticket_fts_ticket_delete
AFTER DELETE ON ticket
BEGIN
    DELETE FROM ticket_fts WHERE rowid = OLD.id;
END;

CREATE TRIGGER ticket_fts_comment_insert
AFTER INSERT ON comment
BEGIN
    DELETE FROM ticket_fts WHERE rowid = NEW.ticket_id;
    INSERT INTO ticket_fts (rowid, title, description, comments)
    SELECT t.id,
           t.title,
           (SELECT b.content FROM text_blob AS b WHERE b.hash = t.description_blob),
           (SELECT group_concat(b.content, char(10))
              FROM comment AS c JOIN text_blob AS b ON b.hash = c.body_blob
             WHERE c.ticket_id = t.id AND c.removed_at IS NULL AND c.redacted_at IS NULL)
      FROM ticket AS t
     WHERE t.id = NEW.ticket_id;
END;

CREATE TRIGGER ticket_fts_comment_update
AFTER UPDATE OF body_blob, removed_at, redacted_at ON comment
BEGIN
    DELETE FROM ticket_fts WHERE rowid = NEW.ticket_id;
    INSERT INTO ticket_fts (rowid, title, description, comments)
    SELECT t.id,
           t.title,
           (SELECT b.content FROM text_blob AS b WHERE b.hash = t.description_blob),
           (SELECT group_concat(b.content, char(10))
              FROM comment AS c JOIN text_blob AS b ON b.hash = c.body_blob
             WHERE c.ticket_id = t.id AND c.removed_at IS NULL AND c.redacted_at IS NULL)
      FROM ticket AS t
     WHERE t.id = NEW.ticket_id;
END;

CREATE TRIGGER ticket_fts_comment_delete
AFTER DELETE ON comment
BEGIN
    DELETE FROM ticket_fts WHERE rowid = OLD.ticket_id;
    INSERT INTO ticket_fts (rowid, title, description, comments)
    SELECT t.id,
           t.title,
           (SELECT b.content FROM text_blob AS b WHERE b.hash = t.description_blob),
           (SELECT group_concat(b.content, char(10))
              FROM comment AS c JOIN text_blob AS b ON b.hash = c.body_blob
             WHERE c.ticket_id = t.id AND c.removed_at IS NULL AND c.redacted_at IS NULL)
      FROM ticket AS t
     WHERE t.id = OLD.ticket_id;
END;
