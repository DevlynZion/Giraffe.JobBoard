// Package output prints what every CLI command answers: human text or one JSON envelope on standard
// output, notices on standard error, and the exit code of a failure. Human text is sanitised, and
// ticket content is kept apart from JobBoard's own messages (Design §4.1, §11.1).
package output
