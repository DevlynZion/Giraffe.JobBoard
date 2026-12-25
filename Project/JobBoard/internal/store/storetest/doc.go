// Package storetest gives tests a store without the cost of its migrations: it migrates one empty store
// per test process and gives each test its own copy of the database files. Only tests may import it.
package storetest
