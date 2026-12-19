// Package instance runs the instance role in one process. Run creates the data folder and its
// secrets folder with owner-only permissions, reads and writes the non-secret instance.json
// (listen address, profile, data paths), opens both stores and applies migrations, initialises the
// instance row (printing the one-time bootstrap code on first start only), merges the built-in AI
// catalogue, starts the instance clock and scheduler with every registered job, and serves HTTP on
// loopback. When its context ends it shuts down gracefully: it stops accepting, lets in-flight
// requests finish (up to ShutdownTimeout), stops the scheduler and closes the stores. Housekeeping
// jobs are added with RegisterJobs; HTTP routes with api.Register. The Team profile is on hold and
// is refused.
package instance
