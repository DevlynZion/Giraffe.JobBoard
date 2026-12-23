// Package backup is the backup service: consistent online backups of both database files, their
// schedule and retention, and later restore and the new-epoch procedure. A backup is a folder
// <UTC timestamp>-<kind> with jobboard.db, security.db and, written last, SHA256SUMS; a folder
// without SHA256SUMS is incomplete. The backup row is written before the files and finished after
// them, so no write waits while files are copied; Recover settles the rows a stopped instance left
// unfinished. One backup is taken at a time. Never call Take or EnsureRecent inside a store
// transaction: they write their own. PreUpgrade takes the backup before pending migrations, when
// there is no open store yet; RecordPreUpgrades adds the rows afterwards, also of the backups that
// failed starts left.
package backup
