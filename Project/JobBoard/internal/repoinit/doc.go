// Package repoinit is the repository installer behind init, repo upgrade and repo remove. It
// computes a Plan of file operations from the embedded templates and the state of a repository, shows
// it as a preview, and applies it to the .jobboard/ configuration, the managed files and the managed
// sections, without ever losing text that JobBoard did not write.
package repoinit
