// Package instance owns the single instance row: it creates it on first start with a random
// instance UID, epoch 1 and a one-time bootstrap code (only its SHA-256 is stored), and it runs the
// instance clock. The instance clock counts running time in milliseconds: each tick adds the wall
// time since the previous tick, capped at two tick intervals so downtime never counts, and adds
// nothing while the instance is in maintenance mode. On start and on leaving maintenance mode it
// records a grace deadline on the instance clock, before which stale detection, auto-close and
// idle-disable do nothing. Timed rules compare instance-clock values; expiry of credentials
// (enrollment credentials, invitations, sessions, step-ups) uses the wall clock instead, so that a
// long outage never extends them.
//
// Maintenance switches maintenance mode through the write pipeline: Set for a human with step-up,
// SetOnHost for the operator with access to the data folder. Both record activity and a security
// event, and leaving starts the grace period of grace_period_ms. A running instance follows the switch
// at its next tick, which reads the flag and the grace deadline from the database. CheckWritable
// refuses writes meanwhile; which HTTP writes still pass is decided in internal/api.
//
// Never read the instance clock inside a write transaction: read it before the transaction starts and
// use that value inside. A tick holds the clock's lock while it waits for the single database writer,
// so a read that waits for the clock while it holds the writer deadlocks with it.
package instance
