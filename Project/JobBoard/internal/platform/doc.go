// Package platform holds the OS-specific code: the instance manager (starts, stops and registers
// the instance as a per-user login item for Solo or a system service for Team), credential storage
// in the OS credential store via go-keyring, process start time, owner-only file permissions, and lock files.
package platform
