// Package client is the API client library shared by the CLI, terminal UI and heartbeat helper. Each
// endpoint group has its own file of typed methods. Every write carries a request key that its retries
// reuse; a write whose response is lost is retried and, when still unanswered, reported as
// outcome_unknown, never as success. "Rate limited" answers are waited out. The client refuses writes
// once the instance says it is too old, and offers a notice when a newer version is recommended.
// InstanceStore keeps the instance addresses the user has confirmed in instances.json. It also holds the
// identity resolver, which decides which account a CLI call acts as and fails closed.
package client
