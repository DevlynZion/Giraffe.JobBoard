// Package store is the only code that touches SQL and the only package that imports the SQLite
// driver. Queries are generated with sqlc; numbered migrations are embedded and applied at start.
// It exposes typed functions and a transaction helper. Options.ExistingOnly opens the stores of an
// instance that may be running: it refuses to create or migrate them. Options.BeforeUpgrade is called
// once, before the first pending migration of either store, unless no instance has used the stores yet. CopyDatabases
// writes a consistent copy of both files, also while an instance uses them. Options.TaskDir opens a task
// store outside the data folder, such as a restored copy next to the live one. FoldDatabase folds the
// write-ahead log of a database nobody uses into its file, and is ErrInUse when somebody does; only then may
// ReplaceDatabase put another file in its place, because a log left behind would be applied to the new file.
// LongestWrite tells how long the oldest write transaction in flight, running or waiting its turn, has taken.
package store
