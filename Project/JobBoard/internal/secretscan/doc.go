// Package secretscan finds text that looks like a credential, such as an access token or a private
// key, so a write can warn the author before saving (Design §4.1). A finding names the kind of
// secret and its byte offset, never the matched value. Services reject a write with findings as
// possible_secret unless the request sets confirm_possible_secret.
package secretscan
