// Package instance runs the instance role in one process. Run creates the data folder and its
// secrets folder with owner-only permissions (POSIX modes, or a protected DACL on Windows; an
// existing folder with wider permissions is tightened and logged), reads and writes the
// non-secret, owner-only instance.json (listen address, profile, data paths), opens both stores
// and applies migrations (after a pre-upgrade backup), initialises the instance row (on first start only, printing the one-time
// bootstrap code and writing it to the owner-only file secrets/bootstrap-code for the Solo setup to
// read), attaches the event hub to the write pipeline, merges the built-in AI catalogue, starts the
// instance clock and scheduler with every registered job, and serves HTTP on loopback with the
// event feed and the request rate limiter (built from the profile and the rate limit settings, and
// fed by failed token checks). While the bootstrap code is unused, each start prints the join link
// http://localhost:<port>/join?bootstrap=1; the code file is removed when the code is used, and at
// start if the code was used already. When its context ends it shuts down gracefully: it stops
// accepting, lets in-flight requests finish (up to ShutdownTimeout), stops the scheduler and closes
// the stores. Housekeeping jobs are added with RegisterJobs; HTTP routes with api.Register. The Team
// profile is on hold and is refused. IssueRecoveryCode issues a recovery code on the host by opening
// the stores directly, also while the instance runs.
package instance
