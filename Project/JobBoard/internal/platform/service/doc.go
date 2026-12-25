// Package service registers a Solo instance as a login item of the current user, without admin
// rights: a Scheduled Task on Windows (schtasks), a LaunchAgent on macOS (launchctl) and a systemd
// user unit on Linux (systemctl --user). Open returns the Manager of the running operating system.
// The definitions and commands of all three are built in files without a build constraint, so their
// tests run everywhere; only the choice of the Manager is per operating system. The task starts the
// instance through conhost --headless, because a console program started by the Task Scheduler
// would otherwise show a window that ends the instance when it is closed. The unit drops standard
// output, which carries the bootstrap code on the first start, and sends standard error, which
// carries the log, to the journal.
package service
