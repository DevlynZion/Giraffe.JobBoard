# internal/client

API client library shared by the CLI, terminal UI and heartbeat helper. Adds request keys, honours "retry after", verifies the instance's certificate fingerprint and reports version compatibility. Also the identity resolver, which decides which account a CLI call acts as and fails closed.

Source: `Document/Architecture.md` §3.1, §3.2 and §3.3.
