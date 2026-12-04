# Vendored files of the wiki

`vendor/` holds two files of other projects for the page of the wiki. They are copies of the files of the same name in `internal/ui/static/vendor`, which the window of the git store uses until the cutover. `//go:embed` puts them into the executable, and the server serves them from its own origin, under `/-/static/vendor/`. memcore never fetches them at run time. So the page:
- needs no CDN;
- works offline;
- loads only scripts that its Content Security Policy allows, `script-src 'self'`.

`static_test.go::TestVendorHashes` checks each file against the SHA-256 below.

## `vendor/marked.umd.js`

marked turns Markdown into HTML. The page loads it with a plain `<script>` tag, which sets `globalThis.marked`.

- **Version:** 18.1.3
- **License:** MIT
- **Source:** `https://cdn.jsdelivr.net/npm/marked@18.1.3/lib/marked.umd.js`
- **SHA-256:** `c34a221dc89e91833a88822e7717b8a0cf27118f8c9a8779dffb48a6be31f97a`

## `vendor/purify.min.js`

DOMPurify removes scripts, handlers and styles from the HTML of a document. It sets `globalThis.DOMPurify`.

- **Version:** 3.4.17
- **License:** MPL-2.0 or Apache-2.0
- **Source:** `https://cdn.jsdelivr.net/npm/dompurify@3.4.17/dist/purify.min.js`
- **SHA-256:** `cd37898f9782adf54820c413191b5691803f0f137c799d6edcfd38523b4c2c31`

## Update a file

Download the new version over the old file, and hash it:

```sh
curl -fsSL "https://cdn.jsdelivr.net/npm/marked@<version>/lib/marked.umd.js" \
  -o internal/wiki/static/vendor/marked.umd.js
shasum -a 256 internal/wiki/static/vendor/marked.umd.js
```

Change the version, the source and the SHA-256 in this file in the same commit.
