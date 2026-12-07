// @vitest-environment node
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";
import { describe, expect, it } from "vitest";

const editor = fileURLToPath(new URL(".", import.meta.url));
function productionSources(folder: string) {
  return readdirSync(join(editor, folder)).filter(name => /(?<!\.test)\.tsx?$/.test(name));
}
function dependencies(folder: string, file: string) {
  const source = readFileSync(join(editor, folder, file), "utf8");
  return ts.preProcessFile(source, true, true).importedFiles.map(entry => entry.fileName);
}
function expectAllowed(folder: string, file: string, allowed: ReadonlySet<string>) {
  expect(dependencies(folder, file).filter(specifier => !allowed.has(specifier)), file).toEqual([]);
}

describe("editor dependency direction", () => {
  it("keeps the editor domain independent of React, forms, and presentation", () => {
    const files = productionSources("domain");
    expect(files.length).toBeGreaterThan(0);
    const allowed = new Set(["../../api", "../operations", ...files.map(file => "./" + file.replace(/\.ts$/, ""))]);
    for (const file of files) expectAllowed("domain", file, allowed);
  });

  it("keeps resource forms as leaves with shared controls, not cross-resource imports", () => {
    const base = ["react", "../../api", "../operations", "../studio-copy", "../resource-selection"];
    expectAllowed("forms", "fields.tsx", new Set(base));
    expectAllowed("forms", "conditions.tsx", new Set([...base, "./fields"]));
    for (const file of productionSources("forms").filter(name => name !== "fields.tsx" && name !== "conditions.tsx")) {
      expectAllowed("forms", file, new Set([...base, "./fields", "./conditions"]));
    }
  });

  it("keeps presentation independent of Workbench and controller implementations", () => {
    const allowed = new Set([
      "react", "lucide-react", "../../api", "../../sessions/cleanup", "../domain/head-operation", "../domain/workbench-state",
      "../domain/editor-contracts", "../PropertyForms", "../resource-selection", "../studio-copy",
      "../../application/chrome", "../../application/navigation", "../../application/locale", "./ProposalCardMetadata",
    ]);
    const files = productionSources("presentation");
    expect(files.length).toBeGreaterThan(0);
    for (const file of files) expectAllowed("presentation", file, allowed);
  });
});
