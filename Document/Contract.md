# Giraffe.JobBoard — Contract

Generated from `Project/JobBoard/internal/contract`. Do not edit by hand: change the Go table and run
`go test ./internal/contract -update` from `Project/JobBoard`.

Contract version: **1**

This is the published, versioned contract of Design §11.1: the error codes the API returns and the
exit codes the CLI exits with. Codes are append-only. Changing a code's meaning, HTTP status or exit
code, or removing one, requires a new contract version.

- Exit code 0 means success.
- Exit code 1 means an unexpected error or a usage error (bad flags or arguments).
- Every other exit code is listed below and never reused.
- Source `client` codes are raised by the CLI itself; the instance never returns them.

## Error codes

| Code | HTTP status | Exit code | Source | Meaning |
| --- | --- | --- | --- | --- |
| `ok` | 200 | 0 | server | The command succeeded. |
| `not_found` | 404 | 2 | server | The board, ticket, epic, account or other object does not exist or is not visible to the caller. |
| `already_claimed` | 409 | 3 | server | The ticket is already claimed, by another account or by the caller; details name the holder and since when. |
| `blocked` | 409 | 4 | server | The ticket has open dependencies; details list the blockers. |
| `conflict` | 409 | 5 | server | The object changed since it was read, or the request clashes with its current state. |
| `no_work` | 404 | 6 | server | claim-next or review-next found no ticket the caller may take. |
| `not_enrolled` | 403 | 7 | server | The agent is not enrolled on this instance. |
| `identity_not_resolved` | 401 | 8 | server | The caller's identity could not be resolved; identity fails closed. |
| `rate_limited` | 429 | 9 | server | Too many requests; details give the retry-after time. |
| `connection_error` | 503 | 10 | client | The client could not reach the instance; the request was not sent. |
| `outcome_unknown` | 504 | 11 | client | The request was sent but the response was lost; retry with the same request key. |
| `forbidden` | 403 | 12 | server | The caller lacks the permission for this action. |
| `invalid_input` | 400 | 13 | server | The request or one of its fields is invalid. |
| `too_large` | 413 | 14 | server | The request or a field exceeds its size limit. |
| `possible_secret` | 422 | 15 | server | The text looks like it contains a secret and was refused. |
| `taken_over` | 409 | 16 | server | The caller's claim was taken over by another account; stop work on the ticket. |
| `stale` | 409 | 17 | server | The caller's claim went stale; stop work on the ticket. |
| `at_risk` | 409 | 18 | server | The caller's claim is at risk of going stale; stop work on the ticket. |
| `account_disabled` | 403 | 19 | server | The caller's account is disabled. |
| `step_up_required` | 403 | 20 | server | The action needs step-up confirmation by a human. |
| `maintenance` | 503 | 21 | server | The instance is in maintenance mode; writes are refused. |
| `client_too_old` | 426 | 22 | server | The client is older than the instance accepts; upgrade the client. |
| `schema_too_new` | 503 | 23 | server | The database schema is newer than this binary understands; upgrade the instance. |
| `review_not_enabled` | 409 | 24 | server | Reviews are not enabled on this board. |
| `claim_limit` | 409 | 25 | server | The agent already holds the board's maximum number of active claims. |
| `internal` | 500 | 26 | server | An unexpected error on the instance. |
| `setup_problem` | 409 | 27 | client | jobboard doctor found something that is broken or needs attention; the checks say what. |
| `github_unavailable` | 502 | 28 | server | GitHub did not answer, refused the instance's GitHub App or limits its calls; details say why and, when known, when to try again. A wait for pull requests also gets it when the GitHub gateway is off; its details say how often to ask GitHub directly. |

## JSON output

With `--json` a command prints exactly one JSON object on one line of standard output. Notices go to
standard error. New fields may appear; removing or changing one requires a new contract version.

- Success: `{"contract":"1","ok":true,"acted_as":"<account>","data":…}`. `acted_as` is present when the
  command changed data on an instance through an account. A list has `data.items` and, when there is
  more, `data.next_cursor`.
- Failure: `{"contract":"1","ok":false,"error":{"code":…,"message":…,"details":{…}}}`. `code` is a code of
  the table above, or `unexpected` for exit code 1. `details.request_key` is the key a write was sent with.
  A code from a newer instance that this CLI does not know is passed on, with exit code 1.
- When the checks of `jobboard doctor` do not pass, the failure also has `data`, with one object per check in
  `data.checks`; its `error.code` is `setup_problem`. `jobboard init` ends with the same checks, so it can fail the same way
  after it has set up the repository, and it also has `data` when only its commit failed. No other failure has `data`.
- Control and bidirectional formatting characters inside strings are written as `\u` escapes.
- `--help`, `help` and `completion <shell>` print text, also with `--json`.
