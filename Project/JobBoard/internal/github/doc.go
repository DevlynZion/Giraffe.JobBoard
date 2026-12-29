// Package github is the GitHub client: it uses the instance's own GitHub App credential for repository
// linking, batched PR status sync, gateway polling, issue import and budget reserve tracking. Client
// signs a short-lived JWT with the App's private key, exchanges it for an installation token that it
// keeps until 5 minutes before it expires, and calls the REST and GraphQL APIs with that token. It
// asks its Source for the credential on every call, so a new credential takes effect without a
// restart. Budget keeps the hourly budget and the time of the next allowed call in github_state:
// AllowScheduled says whether scheduled work may call GitHub now, PollInterval how often the gateway
// may, and no call at all is made before the time a rate-limit answer named. PullRequests asks for the
// status of many pull requests of one repository in one GraphQL query; one that GitHub does not answer
// in full fails alone. A credential never prints its key.
package github
