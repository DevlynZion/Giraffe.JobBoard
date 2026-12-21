CREATE TABLE board_key_reservation (
    key         TEXT    PRIMARY KEY CHECK (key NOT GLOB '*[^A-Z]*' AND length(key) BETWEEN 2 AND 6),
    board_id    INTEGER NOT NULL REFERENCES board (id),
    reserved_at INTEGER NOT NULL
) STRICT;

INSERT INTO board_key_reservation (key, board_id, reserved_at)
SELECT key, id, created_at FROM board;

CREATE TRIGGER board_key_reserved_insert
BEFORE INSERT ON board
WHEN EXISTS (SELECT 1 FROM board_key_reservation WHERE key = NEW.key)
BEGIN
    SELECT RAISE(ABORT, 'board key was used by another board and is never reused');
END;

CREATE TRIGGER board_key_reserved_update
BEFORE UPDATE OF key ON board
WHEN NEW.key IS NOT OLD.key
    AND EXISTS (SELECT 1 FROM board_key_reservation WHERE key = NEW.key AND board_id IS NOT OLD.id)
BEGIN
    SELECT RAISE(ABORT, 'board key was used by another board and is never reused');
END;

CREATE TRIGGER board_key_reserve_insert
AFTER INSERT ON board
BEGIN
    INSERT INTO board_key_reservation (key, board_id, reserved_at) VALUES (NEW.key, NEW.id, NEW.created_at);
END;

CREATE TRIGGER board_key_reserve_update
AFTER UPDATE OF key ON board
WHEN NEW.key IS NOT OLD.key
BEGIN
    INSERT OR IGNORE INTO board_key_reservation (key, board_id, reserved_at) VALUES (NEW.key, NEW.id, NEW.updated_at);
END;
