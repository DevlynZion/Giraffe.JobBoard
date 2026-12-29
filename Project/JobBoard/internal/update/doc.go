// Package update finds the latest release of JobBoard on GitHub and installs it (Design §14.1).
// Source.Latest reads the public Releases API without any credential. Source.Download fetches
// SHA256SUMS, its signature and the archive for this operating system and processor, checks the
// signature with the public key built into the program and then the checksum, and only then opens the
// archive and returns the program in it. The checksums name the archive with its version, so files of
// an older release cannot pass for a newer one. Replace and Remove change the program file; on Windows
// a running program can only be renamed, not overwritten or deleted, so they move it aside.
package update
