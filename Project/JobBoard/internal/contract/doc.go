// Package contract holds the published, versioned contract shared by the server and the client:
// the contract version and the table of error codes, each with its HTTP status and CLI exit code.
// Codes are append-only; changing a code's meaning or number requires bumping ContractVersion.
package contract
