// Package fsperm makes files and folders owner-only. On Linux and macOS it sets the POSIX modes
// 0700 on folders and 0600 on files. On Windows it sets a protected DACL, with inheritance from the
// parent turned off, that grants full control to the current user, SYSTEM and the built-in
// Administrators group only; a folder's entries are inherited by everything created inside it
// later. Each call reports whether the permissions had to change.
package fsperm
