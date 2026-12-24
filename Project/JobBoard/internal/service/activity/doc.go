// Package activity reads the history of a board (Design §7.1). List answers entries newest first, one
// page at a time, keyed by ID so that new entries never shift later pages. Every member of the board
// may read it; for anyone else the board does not exist. A filter limits it to one ticket, or to an
// epic's own entries without those of its tickets. Entries of cleared-out tickets and epics are left
// out, so every entry listed is one that redaction finds too. Long texts stay references to their
// hash, and the token and session of an entry are never read. Nothing here writes: services append
// their own entries through the write pipeline.
package activity
