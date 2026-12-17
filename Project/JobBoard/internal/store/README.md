# internal/store

Store: the only code that touches SQL and the only package that imports the SQLite driver. Queries are generated with `sqlc`; numbered migrations are embedded and applied at start. Exposes typed functions and a transaction helper.

Source: `Document/Architecture.md` §3.1, §3.2 and §3.3.
