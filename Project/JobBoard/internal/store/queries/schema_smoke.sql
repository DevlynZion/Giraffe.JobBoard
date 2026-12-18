-- name: SchemaSmokeCounts :one
SELECT
    (SELECT count(*) FROM board)  AS boards,
    (SELECT count(*) FROM ticket) AS tickets,
    (SELECT count(*) FROM account) AS accounts;
