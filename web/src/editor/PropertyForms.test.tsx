import { useState } from "react";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Operation, WorkDefinition } from "../api";
import type { ResourceSelection } from "./domain/editor-contracts";
import { applyOperations, serializeOperations } from "./operations";
import { PropertyForms } from "./PropertyForms";
import { ResourceInspector } from "./presentation/ResourceInspector";

const condition = { all: [{ variable: "score", equals: 1 }] };
const definition: WorkDefinition = {
  schemaVersion: 1,
  title: "Fixture",
  characters: { keeper: { name: "Keeper", persona: "Helpful" } },
  opening: { characterId: "keeper", text: "Welcome." },
  entryPageId: "hall",
  pages: { hall: { title: "Hall", layout: { kind: "scene", aspectRatio: 2 }, elements: [] } },
  variables: { score: { type: "number", default: 1 } },
  actions: { enter: { when: condition, effects: [] } },
  worldbook: { lore: { enabled: true, keywords: ["door"], when: condition, content: "Lore" } },
  assets: {},
};

describe("resource forms", () => {
  it("rejects invalid page numbers and emits a typed operation preserving the exact valid literal", () => {
    const onValidityChange = vi.fn();
    const onOperation = vi.fn<(op: Operation) => void>();
    render(<PropertyForms
      definition={definition} selection={{ kind: "page", id: "hall" }}
      assets={[]} capabilities={null} onRemoveElement={vi.fn()}
      onOperation={onOperation} onValidityChange={onValidityChange}
    />);
    const ratio = screen.getByRole("textbox", { name: "Aspect ratio (width / height)" });
    fireEvent.change(ratio, { target: { value: "2e" } });
    expect(ratio).toHaveAttribute("aria-invalid", "true");
    expect(onOperation).not.toHaveBeenCalled();
    expect(onValidityChange).toHaveBeenLastCalledWith(false);

    fireEvent.change(ratio, { target: { value: "2.00e0" } });
    expect(onValidityChange).toHaveBeenLastCalledWith(true);
    expect(onOperation).toHaveBeenCalledTimes(1);
    expect(onOperation.mock.calls[0][0]).toMatchObject({ op: "upsert_page", id: "hall" });
    expect(serializeOperations([onOperation.mock.calls[0][0]])).toContain('"aspectRatio":2.00e0');
  });

  it.each<{ selection: ResourceSelection; op: Operation["op"] }>([
    { selection: { kind: "action", id: "enter" }, op: "upsert_action" },
    { selection: { kind: "worldbook", id: "lore" }, op: "upsert_worldbook_entry" },
  ])("unregisters an invalid predicate when removed from $selection.kind", ({ selection, op }) => {
    const onValidityChange = vi.fn();
    const operations = vi.fn<(next: Operation) => void>();
    function Harness() {
      const [workingDefinition, setDefinition] = useState(definition);
      return <PropertyForms
        definition={workingDefinition} selection={selection}
        assets={[]} capabilities={null} onRemoveElement={vi.fn()}
        onValidityChange={onValidityChange} onOperation={next => {
          operations(next);
          setDefinition(prev => applyOperations(prev, [next]));
        }}
      />;
    }
    render(<Harness />);
    fireEvent.change(screen.getByRole("textbox", { name: "Equals (JSON literal)" }), {
      target: { value: "true" },
    });
    expect(onValidityChange).toHaveBeenLastCalledWith(false);
    expect(operations).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "Remove predicate" }));
    expect(screen.queryByRole("textbox", { name: "Equals (JSON literal)" })).not.toBeInTheDocument();
    expect(onValidityChange).toHaveBeenLastCalledWith(true);
    expect(operations).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ op }));
  });

  it("keeps invalid text on ordinary rerender and resets it only when the form key changes", () => {
    const onValidityChange = vi.fn();
    const props = {
      definition, selection: { kind: "page", id: "hall" } as const, blocked: false,
      assets: [], capabilities: null, onOperation: vi.fn(), onRemoveElement: vi.fn(), onValidityChange,
    };
    const { rerender } = render(<ResourceInspector {...props} formKey="page:hall:base:0" />);
    const getRatio = () => screen.getByRole("textbox", { name: "Aspect ratio (width / height)" });
    fireEvent.change(getRatio(), { target: { value: "-" } });
    expect(onValidityChange).toHaveBeenLastCalledWith(false);
    rerender(<ResourceInspector {...props} blocked formKey="page:hall:base:0" />);
    expect(getRatio()).toHaveValue("-");
    expect(getRatio()).toBeDisabled();

    rerender(<ResourceInspector {...props} formKey="page:hall:base:1" />);
    expect(getRatio()).toHaveValue("2");
    expect(onValidityChange).toHaveBeenLastCalledWith(true);
  });
});
