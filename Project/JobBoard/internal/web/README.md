# internal/web

Web UI handlers: server-rendered Go templates with htmx fragments and SortableJS drag-and-drop, with templates and static assets embedded in the binary. They use the same services as the API, require a CSRF token on every write and send a strict CSP.

Source: `Document/Architecture.md` §3.1, §3.2 and §3.3.
