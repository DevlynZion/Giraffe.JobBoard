// Package cli is the cobra CLI: the commands, human-readable and JSON output, the versioned
// exit-code contract and output sanitising (control characters and escape sequences stripped).
// Commands print only through the output package and reach the instance through the app's seams,
// which choose the instance, the board and the identity from the global flags, the environment and
// the repository configuration. The work commands remember a worktree's claims in its own git folder, so
// release, heartbeat and review need no ticket ID, and start the heartbeat helper after an agent's claim.
// Administrative commands go through withStepUp, which waits for the confirmation in the browser.
package cli
