import { describe, expect, it } from "vitest";
import { generationDefaults } from "./generation-defaults";

describe("SVG brief defaults", () => {
  it("names an ordinary scene without assuming any of its objects need marks", () => {
    expect(generationDefaults("画一片傍晚的森林，有野花和石板路", "Untitled")).toEqual({
      name: "傍晚的森林", width: "640", height: "400", marks: "",
    });
    expect(generationDefaults("Draw a 3x4 panel grid. Do not mark circles.", "Untitled")).toEqual({
      name: "3x4 panel grid", width: "640", height: "400", marks: "",
    });
  });

  it("uses explicit canvas, title and mark instructions without interpreting an ordinary object as a mark", () => {
    expect(generationDefaults("绘制林间小屋\n名称：黄昏小屋\n画布：720×1280\n物体标记：门、餐桌。", "Untitled")).toEqual({
      name: "黄昏小屋", width: "720", height: "1280", marks: "门、餐桌。",
    });
    expect(generationDefaults("画一个森林，尺寸是 9:16，把石板路标出来。", "Untitled")).toMatchObject({
      width: "360", height: "640", marks: "石板路",
    });
    expect(generationDefaults("不要把石板路标出来。", "Untitled").marks).toBe("");
    expect(generationDefaults("Title: Room\nSize: 150x0", "Untitled").height).toBe("0");
    expect(generationDefaults("Draw a lantern room in portrait orientation.", "Untitled")).toMatchObject({
      name: "lantern room", width: "400", height: "640",
    });
  });

  it("keeps fallback names bounded by Unicode code points", () => {
    expect(generationDefaults(" \n", "未命名插图").name).toBe("未命名插图");
    expect(generationDefaults("𐐨".repeat(100), "Untitled").name).toBe("𐐨".repeat(32));
  });
});
