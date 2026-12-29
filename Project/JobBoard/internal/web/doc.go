// Package web holds the web UI handlers: server-rendered Go templates with htmx fragments and
// SortableJS drag-and-drop, with templates and static assets embedded in the binary. They use the
// same services as the API, require a CSRF token on every write and send a strict CSP.
//
// Site.Routes adds the pages to the API's router, so authentication, rate limits, maintenance mode,
// request keys and logging are the API's own. Each page has its own file, registered with register
// from an init function, and its own template in templates/pages, which defines "content" and may
// define "scripts" for assets only that page needs; templates in templates/partials are shared. A
// page handler gets the signed-in human and answers with render, which sends the whole page, or
// only its content when htmx asks for a fragment, or with fragment, which sends one named template.
// A returned error becomes a redirect to the sign-in page, an error page, or, for htmx, a plain-text
// notice. Pages may not hold inline scripts, inline styles or event-handler attributes.
//
// A page with live updates takes its view.Live from liveBoard before it reads its data, and marks
// every element that can change with id, data-live-src (the URL that answers its replacement),
// optionally data-live-on (space-separated event entities), data-live-ticket or data-live-epic
// (only events about that ticket or epic), data-live-also (space-separated ticket and epic IDs whose own
// events count too, and those of tickets blocked by one of them) and data-live-fields (only events that
// change one of these fields). app.js requests the marked elements that a change concerns.
// A <dialog data-modal> that a response puts in an element with data-dialogs opens at once. Refusals of
// its writes show in its data-notice element, and it closes when a response replaces anything outside
// data-dialogs.
// An element inside another one that is replaced is not requested by itself. A response may replace other
// elements too with hx-swap-oob; the progress of all swimlanes is one such request.
// The cards of the board page are not marked: app.js finds them by data-card, asks the board's cards
// address (data-cards) for those a change concerns, and puts each in its place by the sort key in its
// data attributes, in the swimlane of its epic (data-lane) when the board is grouped by epic. That key
// must stay the order ticket.List uses. On a filtered board that address holds the filter, so a card it does
// not answer leaves the board; data-filter-text makes comments count as changes of their ticket, and
// data-filter-blocked has the columns or swimlanes read again when a change may block or unblock others.
// A form with data-passkey runs a passkey ceremony: app.js calls the API endpoints in data-begin and
// data-finish, then the one in data-then if any, and opens the page in data-next; with
// data-when-needed it runs the ceremony only if data-then is refused without one. Without data-next it
// triggers jobboard:confirmed on the form instead, so that its hx-post repeats the action that data-then
// approved. Its hidden fields are not sent to data-begin.
// An element with data-seconds-left counts down from it, and the page reloads when it reaches zero.
// Administrative writes go through administer, which asks for the step-up in a dialog and sends the form again; an
// adminWrite with refused can answer a refusal as its form with the problem at the field instead of a notice.
// Controls that write outside htmx carry data-write, so that they are disabled while the connection
// is lost; keep forms outside the replaced elements, or a change would discard what is being typed. A form
// that takes the place of a replaced element while someone edits carries its id but no data-live-src.
package web
