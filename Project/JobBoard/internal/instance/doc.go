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
// the stores directly, also while the instance runs. Run holds instance.lock in the data folder, so that
// one process at a time runs the instance; Restore takes the same lock, puts a backup in place while the
// instance is stopped and starts a new epoch. The first start after it prints when that was, and every start
// first completes revocations and account changes that reached only the security store. While it
// serves, Run keeps its process ID, port and process start time in instance.pid and stops when instance.stop appears, which
// RequestStop writes, so an instance without a terminal can be stopped on every operating system. Whoever
// takes instance.lock removes what a crash left of both files just after that, so for a moment instance.pid
// can still name a crashed instance, whose process ID another program may have by now: the start time tells
// the two apart. It is missing when an older version wrote the file or the process could not read it. Run, Restore, TakeBackup, Import and SetGitHubApp wait a few seconds for the lock
// unless an instance serves, because InUse and Inspect take it for a moment; Inspect reads the stores only
// while it holds the lock or an instance serves. Restore also waits for such a reader to close the stores.
// SetGitHubApp puts the App ID and installation ID of the instance's own GitHub App in instance.json and
// its private key in the owner-only file secrets/github-app.pem; the GitHub client of a running instance
// reads both on its next call.
// Run and every host command refuse a backup's folder (one with jobboard.db and SHA256SUMS) as the data
// folder with ErrBackupFolder, before they lock, open or write anything in it. RefuseBackupFolder is that check,
// for callers that start an instance in another process.
// Export writes the data of an instance or a board to a folder, also while the instance runs. Import reads such
// a folder while it holds instance.lock, or into a running instance that is in maintenance mode.
package instance
