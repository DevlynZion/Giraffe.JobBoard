# Vendored web assets

Third-party files embedded in the binary, copied unchanged from the published release package. To update one, download the exact version from the npm registry, check the package's integrity value, replace the file and its licence, and update the row. A unit test compares each file with the SHA-256 here.

| File | Package | Version | Source | Licence | SHA-256 |
| ---- | ------- | ------- | ------ | ------- | ------- |
| `assets/htmx.min.js` | htmx.org | 2.0.11 | `dist/htmx.min.js` in <https://registry.npmjs.org/htmx.org/-/htmx.org-2.0.11.tgz> | [0BSD](licenses/htmx.txt) | `d6fdc75f204e6bdefa99b69bf1e6d4ac69b8a364f77929f45c13476b4000f717` |
| `assets/sortable.min.js` | sortablejs | 1.15.7 | `Sortable.min.js` in <https://registry.npmjs.org/sortablejs/-/sortablejs-1.15.7.tgz> | [MIT](licenses/sortable.txt) | `bf4241bc73fef7f11c59a283a69fe8051cdd31c6d8ff5a2b9ba219e7831fcf76` |
