// Package store is the only code that touches SQL and the only package that imports the SQLite
// driver. Queries are generated with sqlc; numbered migrations are embedded and applied at start.
// It exposes typed functions and a transaction helper. Options.ExistingOnly opens the stores of an
// instance that may be running: it refuses to create or migrate them. Options.BeforeUpgrade is called
// once, before the first pending migration of either store, unless no instance has used the stores yet. CopyDatabases
// writes a consistent copy of both files, also while an instance uses them. Options.TaskDir opens a task
// store outside the data folder, such as a restored copy next to the live one. FoldDatabase folds the
// write-ahead log of a database nobody uses into its file, and is ErrInUse when somebody does; only then may
// ReplaceDatabase put another file in its place, because a log left behind would be applied to the new file.
// LongestWrite tells how long the writer of either database has been held up: the age of the oldest write
// transaction in flight, running or waiting its turn, or the time since the first attempt that could not begin
// or commit, which counts until a write on that database commits. After such an attempt the store tries an empty
// write in the background, at once and then every RecheckPause, until a write commits or the store closes, so a
// database that is rarely written recovers too. LastStorageFailure tells when a write to either database last
// failed because the disk is full or an I/O error occurred.
// PortableTables lists the tables and columns of an export (Document/Export-Format.md), reads their rows and
// inserts them; TablesNotExported lists the others. Every table and column must be in one of the lists.
package store
