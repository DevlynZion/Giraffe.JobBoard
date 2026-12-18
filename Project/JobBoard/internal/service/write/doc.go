// Package write is the one-transaction write pipeline and the only way services change the task
// store. A service calls Pipeline.Do with the request's Meta and a function that makes its change
// through the W it is given; it never opens a task-store write transaction of its own. Inside one
// SQLite write transaction Do checks the request key (the same key and request hash return the stored
// result without running the function again; the same key with a different hash is rejected as
// invalid input), runs the function, and stores its result under the key. Through W the function
// reads and changes data, appends activity entries, stores long text as content-addressed blobs,
// appends board events with the board's next sequence number and bumps ticket revisions. If the
// function or any step fails, the transaction rolls back and nothing is kept. Board events are passed
// to the AfterCommit listeners only after the commit, so no listener ever sees a rolled-back change;
// listeners run on the writer's goroutine and must return quickly. A request key needs an actor
// account, because stored results are kept per account; system writes carry no key.
package write
