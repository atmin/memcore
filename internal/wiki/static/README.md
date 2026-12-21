# External files of the wiki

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

Prism splits code into tokens. For documents and the Version view, `tokens.js` calls `Prism.tokenize`.
For comparisons in Review and History, Git Ribbon calls `Prism.tokenize` in `viewer.js`.
Both paths add each token as text. Check both when updating Prism.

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

## Git Ribbon

The [viewer package](https://github.com/atmin/git-ribbon/tree/v0.11.0/viewer) embeds eleven files from Git Ribbon v0.11.0.
The wiki serves them unchanged under `/-/static/`. `TestViewerHashes` checks each file against these pins.

- `ribbon-theme.css` SHA-256: `14aaac33b4c646410b08d9b15b260d6a325bf96474eb6782752940a874145dc1`
- `viewer.css` SHA-256: `0d931508ca81446af5462c2c71f2df88a19875e477426c97b41065fdf6e9839f`
- `ribbon-reader.css` SHA-256: `9ca9328373f7196183ee9e9db784373a628a83bf9a1bb2e119d1227b38c9005c`
- `ribbon-history.css` SHA-256: `360aec2c2e6cbfe651394cc3f1fe0fe13778cae6ef9b8f44659e27cf76c54c63`
- `ribbon-inspector.css` SHA-256: `ac51024fc6fe3ef97caa81ca56177bf47417da0828112ad13938ba11385b7fa5`
- `viewer.js` SHA-256: `4fdff8b720f41db12bd6c5c691f45f0db30dbd8da40e7d79b8c2ff7f5cfa4cd2`
- `ribbon-reader.js` SHA-256: `150c01628d04071f41c56eba0f9fd0d0e86913bbdbef2fa20fdbf0b3fedd7945`
- `ribbon-markdown.js` SHA-256: `53cbd380fb8a05e37df1b8e66a7af130a735d9894b7614cb4547d8133a1a807f`
- `ribbon-comparison.js` SHA-256: `84e7c67d9bc80022c88d446277e327d5d5c7a9650722940a3f69fbf3d71c030f`
- `ribbon-history.js` SHA-256: `bfd7e4117b0e1e07ad41587ac5b0a6e4df2d2d2fa812c28f6196fc27ac144283`
- `ribbon-inspector.js` SHA-256: `e21dda0349cb48735a3a4845afab5f79079a7aab1dfd8830a470939aed86552b`

Git Ribbon carries the [Apache License, Version 2.0](https://github.com/atmin/git-ribbon/blob/v0.11.0/LICENSE).

```text

                                 Apache License
                           Version 2.0, January 2004
                        http://www.apache.org/licenses/

   TERMS AND CONDITIONS FOR USE, REPRODUCTION, AND DISTRIBUTION

   1. Definitions.

      "License" shall mean the terms and conditions for use, reproduction,
      and distribution as defined by Sections 1 through 9 of this document.

      "Licensor" shall mean the copyright owner or entity authorized by
      the copyright owner that is granting the License.

      "Legal Entity" shall mean the union of the acting entity and all
      other entities that control, are controlled by, or are under common
      control with that entity. For the purposes of this definition,
      "control" means (i) the power, direct or indirect, to cause the
      direction or management of such entity, whether by contract or
      otherwise, or (ii) ownership of fifty percent (50%) or more of the
      outstanding shares, or (iii) beneficial ownership of such entity.

      "You" (or "Your") shall mean an individual or Legal Entity
      exercising permissions granted by this License.

      "Source" form shall mean the preferred form for making modifications,
      including but not limited to software source code, documentation
      source, and configuration files.

      "Object" form shall mean any form resulting from mechanical
      transformation or translation of a Source form, including but
      not limited to compiled object code, generated documentation,
      and conversions to other media types.

      "Work" shall mean the work of authorship, whether in Source or
      Object form, made available under the License, as indicated by a
      copyright notice that is included in or attached to the work
      (an example is provided in the Appendix below).

      "Derivative Works" shall mean any work, whether in Source or Object
      form, that is based on (or derived from) the Work and for which the
      editorial revisions, annotations, elaborations, or other modifications
      represent, as a whole, an original work of authorship. For the purposes
      of this License, Derivative Works shall not include works that remain
      separable from, or merely link (or bind by name) to the interfaces of,
      the Work and Derivative Works thereof.

      "Contribution" shall mean any work of authorship, including
      the original version of the Work and any modifications or additions
      to that Work or Derivative Works thereof, that is intentionally
      submitted to Licensor for inclusion in the Work by the copyright owner
      or by an individual or Legal Entity authorized to submit on behalf of
      the copyright owner. For the purposes of this definition, "submitted"
      means any form of electronic, verbal, or written communication sent
      to the Licensor or its representatives, including but not limited to
      communication on electronic mailing lists, source code control systems,
      and issue tracking systems that are managed by, or on behalf of, the
      Licensor for the purpose of discussing and improving the Work, but
      excluding communication that is conspicuously marked or otherwise
      designated in writing by the copyright owner as "Not a Contribution."

      "Contributor" shall mean Licensor and any individual or Legal Entity
      on behalf of whom a Contribution has been received by Licensor and
      subsequently incorporated within the Work.

   2. Grant of Copyright License. Subject to the terms and conditions of
      this License, each Contributor hereby grants to You a perpetual,
      worldwide, non-exclusive, no-charge, royalty-free, irrevocable
      copyright license to reproduce, prepare Derivative Works of,
      publicly display, publicly perform, sublicense, and distribute the
      Work and such Derivative Works in Source or Object form.

   3. Grant of Patent License. Subject to the terms and conditions of
      this License, each Contributor hereby grants to You a perpetual,
      worldwide, non-exclusive, no-charge, royalty-free, irrevocable
      (except as stated in this section) patent license to make, have made,
      use, offer to sell, sell, import, and otherwise transfer the Work,
      where such license applies only to those patent claims licensable
      by such Contributor that are necessarily infringed by their
      Contribution(s) alone or by combination of their Contribution(s)
      with the Work to which such Contribution(s) was submitted. If You
      institute patent litigation against any entity (including a
      cross-claim or counterclaim in a lawsuit) alleging that the Work
      or a Contribution incorporated within the Work constitutes direct
      or contributory patent infringement, then any patent licenses
      granted to You under this License for that Work shall terminate
      as of the date such litigation is filed.

   4. Redistribution. You may reproduce and distribute copies of the
      Work or Derivative Works thereof in any medium, with or without
      modifications, and in Source or Object form, provided that You
      meet the following conditions:

      (a) You must give any other recipients of the Work or
          Derivative Works a copy of this License; and

      (b) You must cause any modified files to carry prominent notices
          stating that You changed the files; and

      (c) You must retain, in the Source form of any Derivative Works
          that You distribute, all copyright, patent, trademark, and
          attribution notices from the Source form of the Work,
          excluding those notices that do not pertain to any part of
          the Derivative Works; and

      (d) If the Work includes a "NOTICE" text file as part of its
          distribution, then any Derivative Works that You distribute must
          include a readable copy of the attribution notices contained
          within such NOTICE file, excluding those notices that do not
          pertain to any part of the Derivative Works, in at least one
          of the following places: within a NOTICE text file distributed
          as part of the Derivative Works; within the Source form or
          documentation, if provided along with the Derivative Works; or,
          within a display generated by the Derivative Works, if and
          wherever such third-party notices normally appear. The contents
          of the NOTICE file are for informational purposes only and
          do not modify the License. You may add Your own attribution
          notices within Derivative Works that You distribute, alongside
          or as an addendum to the NOTICE text from the Work, provided
          that such additional attribution notices cannot be construed
          as modifying the License.

      You may add Your own copyright statement to Your modifications and
      may provide additional or different license terms and conditions
      for use, reproduction, or distribution of Your modifications, or
      for any such Derivative Works as a whole, provided Your use,
      reproduction, and distribution of the Work otherwise complies with
      the conditions stated in this License.

   5. Submission of Contributions. Unless You explicitly state otherwise,
      any Contribution intentionally submitted for inclusion in the Work
      by You to the Licensor shall be under the terms and conditions of
      this License, without any additional terms or conditions.
      Notwithstanding the above, nothing herein shall supersede or modify
      the terms of any separate license agreement you may have executed
      with Licensor regarding such Contributions.

   6. Trademarks. This License does not grant permission to use the trade
      names, trademarks, service marks, or product names of the Licensor,
      except as required for reasonable and customary use in describing the
      origin of the Work and reproducing the content of the NOTICE file.

   7. Disclaimer of Warranty. Unless required by applicable law or
      agreed to in writing, Licensor provides the Work (and each
      Contributor provides its Contributions) on an "AS IS" BASIS,
      WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
      implied, including, without limitation, any warranties or conditions
      of TITLE, NON-INFRINGEMENT, MERCHANTABILITY, or FITNESS FOR A
      PARTICULAR PURPOSE. You are solely responsible for determining the
      appropriateness of using or redistributing the Work and assume any
      risks associated with Your exercise of permissions under this License.

   8. Limitation of Liability. In no event and under no legal theory,
      whether in tort (including negligence), contract, or otherwise,
      unless required by applicable law (such as deliberate and grossly
      negligent acts) or agreed to in writing, shall any Contributor be
      liable to You for damages, including any direct, indirect, special,
      incidental, or consequential damages of any character arising as a
      result of this License or out of the use or inability to use the
      Work (including but not limited to damages for loss of goodwill,
      work stoppage, computer failure or malfunction, or any and all
      other commercial damages or losses), even if such Contributor
      has been advised of the possibility of such damages.

   9. Accepting Warranty or Additional Liability. While redistributing
      the Work or Derivative Works thereof, You may choose to offer,
      and charge a fee for, acceptance of support, warranty, indemnity,
      or other liability obligations and/or rights consistent with this
      License. However, in accepting such obligations, You may act only
      on Your own behalf and on Your sole responsibility, not on behalf
      of any other Contributor, and only if You agree to indemnify,
      defend, and hold each Contributor harmless for any liability
      incurred by, or claims asserted against, such Contributor by reason
      of your accepting any such warranty or additional liability.

   END OF TERMS AND CONDITIONS

   APPENDIX: How to apply the Apache License to your work.

      To apply the Apache License to your work, attach the following
      boilerplate notice, with the fields enclosed by brackets "[]"
      replaced with your own identifying information. (Don't include
      the brackets!)  The text should be enclosed in the appropriate
      comment syntax for the file format. We also recommend that a
      file or class name and description of purpose be included on the
      same "printed page" as the copyright notice for easier
      identification within third-party archives.

   Copyright [yyyy] [name of copyright owner]

   Licensed under the Apache License, Version 2.0 (the "License");
   you may not use this file except in compliance with the License.
   You may obtain a copy of the License at

       http://www.apache.org/licenses/LICENSE-2.0

   Unless required by applicable law or agreed to in writing, software
   distributed under the License is distributed on an "AS IS" BASIS,
   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
   See the License for the specific language governing permissions and
   limitations under the License.
```

## Update a file

For marked or DOMPurify, download the new version over the old file and hash it. This example updates marked.

```sh
curl -fsSL "https://cdn.jsdelivr.net/npm/marked@<version>/lib/marked.umd.js" \
  -o internal/wiki/static/vendor/marked.umd.js
shasum -a 256 internal/wiki/static/vendor/marked.umd.js
```

Prism has its own command, in its section above.

Change the version, the source and the SHA-256 in this file in the same commit.

For Git Ribbon, use a release tag. The [viewer contract](https://github.com/atmin/git-ribbon/blob/v0.11.0/viewer/doc.go) describes the read-only interface.
Run these commands from the root of memcore. Replace `<version>` with the release number.

```sh
go get "github.com/atmin/git-ribbon@v<version>"
dir=$(go list -mod=readonly -f '{{.Dir}}' github.com/atmin/git-ribbon/viewer)
shasum -a 256 "$dir"/*.js "$dir"/*.css
git diff -- go.mod go.sum
go list -deps ./cmd/memcore | grep github.com/atmin/git-ribbon
```

Check each file against the release. Only the viewer and textdiff packages should appear in the dependency list.
Update the hashes and the links to the tag. Check the licence against `$dir/../LICENSE`.
Check the routes in `server.go`, the stylesheet order in `index.html` and both imports in `wiki.js`.
Keep `review.js` on `mountComparison` and `history-view.js` on `mountInspector`.
Check the range and endpoint rules in `history-model.js` and `history-reader.js`.
Check that the inspector accepts `actions` and `entry.message` and shows the full version id once.
Check exact counts on equal texts. Review and split groups set `aggregate` to `false`.
The Node test in `internal/wiki/js/ribbon.test.js` loads both exports from the release.

Run the checks below. Use only the temporary store and address that the last command prints.
Check ordinary pages, Review and History at desktop and phone widths, in both colour schemes. Stop the server with Ctrl+C.

```sh
go test -run '^(TestViewerAssets|TestViewerHashes|TestViewerWiring|TestVendorHashes|TestWikiTheme|TestNoInlineScript|TestReviewPageWritesNothing|TestHistoryAPI|TestDocument)$' ./internal/wiki
go test -run '^Test(History|Review|WikiReview|SettingsDiffBytes|ApplySettings|UndoSettings|StoreInitDryRun)' ./internal/commands
go test ./scripts/wiki-check
node --test 'internal/wiki/js/*.test.js'
go run ./scripts/wiki-check
```
