// Package store is the only code that touches SQL and the only package that imports the SQLite
// driver. Queries are generated with sqlc; numbered migrations are embedded and applied at start.
// It exposes typed functions and a transaction helper.
package store
