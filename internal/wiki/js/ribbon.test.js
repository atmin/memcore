import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

const dir = execFileSync("go", ["list", "-mod=readonly", "-f", "{{.Dir}}", "github.com/atmin/git-ribbon/viewer"], {
  cwd: new URL("../../../", import.meta.url), encoding: "utf8",
}).trim();
for (const [component, mount] of [["comparison", "mountComparison"], ["inspector", "mountInspector"]]) {
  test("Git Ribbon exports " + mount, async () => {
    const module = await import(pathToFileURL(join(dir, "ribbon-" + component + ".js")));
    assert.equal(typeof module[mount], "function");
  });
}

test("the released theme includes the wiki controls and the selected row", () => {
  const theme = readFileSync(join(dir, "ribbon-theme.css"), "utf8");
  for (const selector of [".gr-nav", ".gr-link", ".gr-action", ".gr-search", ".gr-result[aria-current]"]) {
    assert.ok(theme.includes(selector), selector);
  }
});
