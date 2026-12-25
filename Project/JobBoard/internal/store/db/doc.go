// Package db is the typed query code that sqlc generates from internal/store/queries. Only this file and
// connection.go are written by hand: Queries.Connection gives the store the connection or transaction of the
// queries, for the statements that it builds from its list of portable tables.
package db
