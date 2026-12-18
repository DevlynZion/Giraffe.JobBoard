// Package errs holds the typed errors the services return. Each sentinel carries its contract code,
// so contract.CodeOf maps it, however deeply wrapped, to the API error code and the CLI exit code.
// Details such as the claim holder, the blockers or the retry-after time travel with the error.
package errs
