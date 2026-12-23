// Package filelock lets one process at a time hold a lock file. TryLock never waits: it fails with ErrLocked
// while another process, or another holder in this one, has the lock. The operating system drops the lock when
// the holder ends, however it ends, so the file may stay behind and means nothing by itself.
package filelock
