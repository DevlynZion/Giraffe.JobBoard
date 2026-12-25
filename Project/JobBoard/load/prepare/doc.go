// Package main prepares the temporary instance of a load test (load/run.sh). It registers the first
// administrator with the bootstrap code and a software passkey, creates the boards on which agents
// review and approve tickets themselves, sets the instance settings given with -setting, issues one
// enrollment credential per board and writes board keys and credentials to the -out file. The API
// has no step-up approval yet, so it approves its own step-ups in the stores of the data folder given with -data-dir.
// It works only on a loopback address and is never part of a jobboard release.
package main
