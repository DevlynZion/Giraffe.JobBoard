// Package securitylog reads the security log for humans (Design §7.2, §11.3). List needs
// authz.ViewSecurityLog, a human with administrative scope and no step-up, and answers entries newest
// first, one page at a time, keyed by time and ID so that new entries never shift later pages. The
// event, account, board and since filters must all match; they compare with what the entry recorded,
// so an account or board that no longer exists can still be asked for, and an unknown value matches
// nothing. Entries hold identifiers only, never secrets. Nothing here writes: services append their
// own events through store.Security.
package securitylog
