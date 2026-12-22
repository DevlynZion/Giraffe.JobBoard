// Package store is the only code that touches SQL and the only package that imports the SQLite
// driver. Queries are generated with sqlc; numbered migrations are embedded and applied at start.
// It exposes typed functions and a transaction helper. Options.ExistingOnly opens the stores of an
// instance that may be running: it refuses to create or migrate them.
package store
