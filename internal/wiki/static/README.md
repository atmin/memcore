# Vendored files of the wiki

`vendor/` holds three files of other projects for the page of the wiki. `//go:embed` puts them into the executable, and the server serves them from its own origin, under `/-/static/vendor/`. memcore never fetches them at run time. So the page:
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

## `vendor/prism.js`

Prism splits the code of a document into tokens. The page calls only `Prism.tokenize`, through `tokens.js`, and writes each token as text.

The page loads Prism with `data-manual`. Without it, Prism highlights each code element with a class `language-<name>` when the page loads. The class may sit on the element or on an element around it. Prism writes that output as HTML.

- **Version:** 1.30.0
- **License:** MIT
- **Source:** `https://registry.npmjs.org/prismjs/-/prismjs-1.30.0.tgz`
- **Integrity:** `sha512-DEvV2ZF2r2/63V+tK8hQvrR2ZGn10srHbXviTlcv7Kpzw8jWiNTqbVgjO3IY8RxrrOUF8VPMQQFysYYYv0YZxw==`
- **SHA-256:** `0ec63980902c47d7a7e6bc6060bbb6d664dcbc29f3e47a3a432b6adc1bc54b7e`

The file joins 17 files `components/prism-<name>.min.js` of the npm tarball, in this order: core, markup, clike, javascript, bash, shell-session, go, python, json, yaml, markdown, css, diff, sql, toml, typescript, rust. A grammar comes after each grammar that it extends, and yaml comes before markdown, for the frontmatter.

Build it from the root of the repo. The integrity of the registry is the SHA-512 of the tarball in base64. The command stops at the first failure, and replaces the file only after the integrity matches:

```sh
(
  set -eu
  want="sha512-DEvV2ZF2r2/63V+tK8hQvrR2ZGn10srHbXviTlcv7Kpzw8jWiNTqbVgjO3IY8RxrrOUF8VPMQQFysYYYv0YZxw=="
  dir=$(mktemp -d)
  curl -fsSL "https://registry.npmjs.org/prismjs/-/prismjs-1.30.0.tgz" -o "$dir/prismjs.tgz"
  got="sha512-$(openssl dgst -sha512 -binary "$dir/prismjs.tgz" | base64)"
  [ "$got" = "$want" ] || { echo "the tarball has the integrity $got, want $want" >&2; exit 1; }
  tar -xzf "$dir/prismjs.tgz" -C "$dir"
  for n in core markup clike javascript bash shell-session go python json yaml markdown css diff sql toml typescript rust; do
    cat "$dir/package/components/prism-$n.min.js"
    printf '\n'
  done > "$dir/prism.js"
  mv "$dir/prism.js" internal/wiki/static/vendor/prism.js
  shasum -a 256 internal/wiki/static/vendor/prism.js
)
```

The `LICENSE` of the tarball, with the SHA-256 `2b947f0901a7ffcf08a89957da9783c0e9c6e72cb6ce8e959f501ab5409e4d2b`:

```text
MIT LICENSE

Copyright (c) 2012 Lea Verou

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in
all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
THE SOFTWARE.
```

## Update a file

Download the new version over the old file, and hash it:

```sh
curl -fsSL "https://cdn.jsdelivr.net/npm/marked@<version>/lib/marked.umd.js" \
  -o internal/wiki/static/vendor/marked.umd.js
shasum -a 256 internal/wiki/static/vendor/marked.umd.js
```

Prism has its own command, in its section above.

Change the version, the source and the SHA-256 in this file in the same commit.
