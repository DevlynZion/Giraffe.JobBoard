// Package export writes the data of an instance, or of one board, to a folder in a versioned JSON Lines
// format, and imports such a folder into another instance (Document/Export-Format.md). The folder has one
// .jsonl file per group of tables and, written last, manifest.json with the row counts and the SHA-256 of
// every file, so a folder without a manifest is incomplete. The tables and columns are listed once, in the
// store's PortableTables; what is left out is listed there too, and a test fails when a new table or column
// is in neither list. Credentials are never exported. An export reads one snapshot, so the instance may run.
//
// Import treats the folder as untrusted: it opens only the files the format names, checks sizes and
// checksums before it writes anything, checks every value again as if a client had sent it, and does
// everything in one transaction, so a refused import changes nothing. IDs move up by the highest ID the
// target has, so they keep their order and never meet an ID that the target uses; accounts and catalogue
// entries that the target knows by name are used as they are.
package export
