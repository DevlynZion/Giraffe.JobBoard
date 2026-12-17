// Package client is the API client library shared by the CLI, terminal UI and heartbeat helper. It
// adds request keys, honours "retry after", verifies the instance's certificate fingerprint and
// reports version compatibility. It also holds the identity resolver, which decides which account a
// CLI call acts as and fails closed.
package client
