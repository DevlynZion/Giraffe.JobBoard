// Package validate holds the shared validators the services run on ticket and epic fields before
// any write: Git branch names, link and pull request URLs and the text and list size limits. Each
// failure is a typed error from errs (ErrInvalidInput or ErrTooLarge) naming the field and the
// limit; values are never truncated.
package validate
