// Package metrics holds the operational measures of an instance (Design §15.1). The Registry counts events
// in memory: requests and errors per route class, claim-next answer times without the time spent waiting for
// work, lost claim races, stale claims, enrollments and failed sign-ins. Its counts start at zero with the
// instance, and its methods do nothing on a nil Registry, so services can count without checking for one. The
// Service adds what the stores know (tickets in Review, the last successful backup, the GitHub budget and the
// client versions in use) and answers the health check, the status report and the Prometheus text format.
package metrics
