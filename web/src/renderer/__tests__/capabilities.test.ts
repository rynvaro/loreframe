import { describe, expect, it } from "vitest";
import {
  COMPONENT_CAPABILITIES,
  ELEMENT_KINDS,
  findComponentCapability,
  findLayoutCapability,
  isInteractiveKind,
  LAYOUT_CAPABILITIES,
  LAYOUT_KINDS,
  rectRuleFor,
} from "../capabilities";

// Pins the frontend capability matrix against the authoritative Go
// descriptors in internal/work/capabilities.go (R-11). The one
// deliberate difference: actionId is a required authored field for
// button/hotspot in Go but never appears in the player projection
// (D3 section 6), so it is absent from the projection contract.

describe("capability matrix", () => {
  it("covers exactly the two layouts and four component kinds", () => {
    expect(LAYOUT_KINDS).toEqual(["chat", "scene"]);
    expect(ELEMENT_KINDS).toEqual(["button", "hotspot", "image", "text"]);
    expect(LAYOUT_CAPABILITIES.map((l) => l.kind)).toEqual(LAYOUT_KINDS);
    expect(COMPONENT_CAPABILITIES.map((c) => c.kind)).toEqual(ELEMENT_KINDS);
  });

  it("matches the Go layout descriptors", () => {
    const chat = findLayoutCapability("chat");
    expect(chat?.requiredFields).toEqual(["characterId"]);
    expect(chat?.forbiddenFields).toEqual(["backgroundAssetId", "aspectRatio"]);
    expect(chat?.flowOnly).toBe(true);
    const scene = findLayoutCapability("scene");
    expect(scene?.requiredFields).toEqual(["backgroundAssetId", "aspectRatio"]);
    expect(scene?.forbiddenFields).toEqual(["characterId"]);
    expect(scene?.flowOnly).toBe(false);
    expect(findLayoutCapability("grid")).toBeUndefined();
  });

  it("matches the Go component descriptors (projection fields)", () => {
    const button = findComponentCapability("button");
    expect(button?.requiredFields).toEqual(["label"]);
    expect(button?.optionalFields).toEqual(["rect"]);
    expect(button?.interaction).toBe("action");
    const hotspot = findComponentCapability("hotspot");
    expect(hotspot?.requiredFields).toEqual(["label", "rect"]);
    expect(hotspot?.optionalFields).toEqual([]);
    expect(hotspot?.interaction).toBe("action");
    const image = findComponentCapability("image");
    expect(image?.requiredFields).toEqual(["assetId"]);
    expect(image?.optionalFields).toEqual(["alt", "rect"]);
    expect(image?.interaction).toBe("display");
    const text = findComponentCapability("text");
    expect(text?.requiredFields).toEqual(["text"]);
    expect(text?.optionalFields).toEqual(["rect"]);
    expect(text?.interaction).toBe("display");
    expect(findComponentCapability("video")).toBeUndefined();
  });

  it("applies the Go rect rules per kind and layout", () => {
    expect(rectRuleFor("button", "chat")).toBe("prohibited");
    expect(rectRuleFor("button", "scene")).toBe("optional");
    expect(rectRuleFor("hotspot", "chat")).toBeUndefined();
    expect(rectRuleFor("hotspot", "scene")).toBe("required");
    expect(rectRuleFor("image", "chat")).toBe("prohibited");
    expect(rectRuleFor("image", "scene")).toBe("required");
    expect(rectRuleFor("text", "chat")).toBe("prohibited");
    expect(rectRuleFor("text", "scene")).toBe("required");
  });

  it("classifies interactive kinds", () => {
    expect(isInteractiveKind("button")).toBe(true);
    expect(isInteractiveKind("hotspot")).toBe(true);
    expect(isInteractiveKind("image")).toBe(false);
    expect(isInteractiveKind("text")).toBe(false);
  });
});
