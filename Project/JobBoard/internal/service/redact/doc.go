// Package redact replaces personal data or a leaked secret in a comment, a ticket or epic description
// version, or a history entry with a visible tombstone, "redacted by <name>, reason: <reason>"
// (Design §7.1, Database-Design §7.3, §7.4). It is an administrative action: human-only, with
// step-up confirmation for the exact target and reason. A comment is redacted with every version its
// history refers to; a description is redacted one version at a time, named by the hash of its text
// and by default the current one. The history entries that refer to the redacted text get the
// tombstone in place of their values and message, texts nothing refers to any more are deleted, the
// search index is compacted because it keeps the words of replaced rows until its segments merge,
// stored idempotent responses that could still carry the content are voided, and older board events
// are dropped so a resuming client refreshes. All of it is one write-pipeline transaction; the
// security event "redact" is written just before that transaction commits and carries identifiers
// only, never the content, a hash of it or the reason.
package redact
