// Package backup is the backup service: consistent online backups of both database files, their
// schedule and retention, and restore. A backup is a folder
// <UTC timestamp>-<kind> with jobboard.db, security.db and, written last, SHA256SUMS; a folder
// without SHA256SUMS is incomplete. The backup row is written before the files and finished after
// them, so no write waits while files are copied; Recover settles the rows a stopped instance left
// unfinished. One backup is taken at a time. Never call Take or EnsureRecent inside a store
// transaction: they write their own. PreUpgrade takes the backup before pending migrations, when
// there is no open store yet; RecordPreUpgrades adds the rows afterwards, also of the backups that
// failed starts left. Restore checks a backup, copies its task store into a staging folder in the data
// folder, starts the new epoch there with the live security store and only then renames it into place, so a
// restore that fails or is interrupted leaves the current task store. A security store is taken from the
// backup only when the data folder has none.
package backup
