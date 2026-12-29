// Package markdown renders ticket, epic and comment Markdown to HTML for the web UI. It uses goldmark
// with GFM tables, strikethrough, task lists and autolinks; raw HTML in the source is escaped, only
// http and https destinations become links (with rel="noopener noreferrer nofollow"), images are
// rendered as links rather than inline images, table cells are aligned with the align attribute because
// the content security policy blocks style attributes, and output is cached in an LRU keyed by the
// SHA-256 of the source.
package markdown
