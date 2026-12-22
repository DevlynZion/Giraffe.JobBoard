// Package settings holds the fixed registry of instance and board settings from Design §9: each key
// has a kind, a built-in default, the levels it may be set at (instance, board or both) and its
// validation. Durations are whole milliseconds and never exceed MaxDuration (100 years). Values are
// stored as JSON in instance_setting and board_setting and are resolved board override, then instance
// value, then built-in default; Get and Set for a board that does not exist or is deleted give
// not_found. Resolve does the same inside a caller's transaction, so a service reads the settings
// it checks in the same transaction as its write. Some defaults depend on the deployment profile or
// on another setting's instance value.
// Set runs in one write.Pipeline transaction: before a value is saved, cross-setting rules such as
// "stale timeout is at least four heartbeat intervals" are checked at instance level and for every
// board that overrides a setting, and a violating change is rejected with invalid_input naming the
// board. A saved change appends a setting.set activity entry with the old and new value.
// When the effective value of a policy_* key changes, Set also writes a policy.change security event
// with the key and both values as its last step before the commit. Set checks no permission and asks
// for no step-up, and its event has no network source: a caller that serves requests must add these and
// pass the web session ID in the write.Meta.
package settings
