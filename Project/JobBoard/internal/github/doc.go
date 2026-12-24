// Package github is the GitHub client: it uses the instance's own GitHub App credential for
// repository linking, batched PR status sync with ETags, gateway polling, issue import and budget
// reserve tracking. Client signs a short-lived JWT with the App's private key, exchanges it for an
// installation token that it keeps until 5 minutes before it expires, and calls the REST and GraphQL
// APIs with that token. It asks its Source for the credential on every call, so a new credential
// takes effect without a restart. Budget keeps the hourly budget and the time of the next allowed
// call in github_state: AllowScheduled says whether scheduled work may call GitHub now, and no call
// at all is made before the time a rate-limit answer named. A credential never prints its key.
package github
