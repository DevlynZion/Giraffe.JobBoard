// Package catalogue owns the instance's single list of AI agent products and their models. A
// built-in list ships in the binary and is merged at every start: missing built-in entries are
// added and existing built-in entries updated, custom entries are never touched and nothing is
// deleted. A built-in entry the release marks retired is retired; a release never un-retires an
// entry a human retired. Humans add custom entries, edit display names and detect signs, and
// retire entries. Every change goes through the write pipeline and records instance-level
// activity; a merge that changes nothing records nothing. Retired entries are hidden from lists by
// default but still resolve by id. Detect names the first built-in product whose environment signs
// match an agent's environment. The Admin methods are for requests: they name entries by key, are for
// humans with administrative scope and need a step-up with the action of the change (ConfirmWith gives
// the service the step-ups); a change that would do nothing is refused before a step-up is asked for.
package catalogue
