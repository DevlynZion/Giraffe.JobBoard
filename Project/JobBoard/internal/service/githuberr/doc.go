// Package githuberr turns the failures of the GitHub client (internal/github) into the errors of the
// contract, with a reason a user can act on. Everything on GitHub's side is github_unavailable: a
// rate limit too, with the time of the next possible call, because clients repeat a rate_limited call
// on their own. An instance without a GitHub App is a conflict. Any other error is returned as it is.
package githuberr
