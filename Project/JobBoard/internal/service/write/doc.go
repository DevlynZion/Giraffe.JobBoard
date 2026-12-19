// Package write is the one-transaction write pipeline and the only way services change the task
// store, with two exceptions: service/instance writes the instance row, its clock and the maintenance
// flag, and auth/token writes api_token rows and the last-used and last-active bookkeeping, each with
// their own short transactions, because those writes record no activity and emit no live events (a
// token revocation also has to commit in security.db first). An admin maintenance toggle that must record activity goes through this pipeline when
// that command lands. A service calls Pipeline.Do with the request's Meta and a function that makes its
// change through the W it is given; it never opens a task-store write transaction of its own. Inside
// one SQLite write transaction Do checks the request key (the same key and request hash return the
// stored result without running the function again; the same key with a different hash is rejected as
// invalid input), runs the function, and stores its result under the key. Through W the function reads
// and changes data, appends activity entries, stores long text as content-addressed blobs, appends
// board events with the board's next sequence number and bumps ticket revisions. If the function or
// any step fails, the transaction rolls back and nothing is kept. Board events are passed to the
// AfterCommit listeners only after the commit, so no listener ever sees a rolled-back change. Each
// listener gets its own copy of the events and runs on the writer's goroutine, so it must return
// quickly; a listener that panics is stopped there and the remaining listeners still run. A request
// key needs an actor account, because stored results are kept per account, and a 32-byte SHA-256
// request hash; system writes carry no key.
package write
