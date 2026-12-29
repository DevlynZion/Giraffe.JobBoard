// Package userpath takes a folder out of the PATH of the current user. On Windows that is the value Path
// in the registry key HKEY_CURRENT_USER\Environment, where install.ps1 adds the program folder. Other
// systems keep the PATH in the profile of a shell, which JobBoard never edits, so Remove does nothing there.
package userpath
