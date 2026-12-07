// These are previewable local defaults, not a model-generated draft.
// Interpret explicit settings only; scene objects are not automatically marks.
export type GenerationDefaults = { name: string; width: string; height: string; marks: string };

const nameLabel = /^(?:名称|标题|name|title)\s*[:：]\s*(.+)$/iu;
const sizeLabel = /^(?:尺寸|画布(?:尺寸)?|size|dimensions|canvas(?: size)?)\s*[:：]\s*(.+)$/iu;
const markLabel = /^(?:物体标记|标记|object marks|marks)\s*[:：]\s*(.+)$/iu;
const naturalMark = /^(?:请)?把([\p{L}\p{Nd}][\p{L}\p{Nd}\p{M}_-]{0,63})(?:标出来|标记出来|设为物体标记)$/u;

export function generationDefaults(brief: string, untitled: string): GenerationDefaults {
  const lines = brief.split(/\r?\n/u).map(line => line.trim()).filter(Boolean);
  const clauses = lines.flatMap(line => line.split(/[，,。；;]/u).map(part => part.trim()));
  const labelValue = (label: RegExp) => lines.map(line => label.exec(line)?.[1]).find(value => value !== undefined);
  const explicitName = labelValue(nameLabel);
  const prose = lines.find(line => !nameLabel.test(line) && !sizeLabel.test(line) && !markLabel.test(line)) ?? "";
  const title = (prose.split(/[，,。；;.!?！？]/u)[0] ?? "")
    .replace(/^(?:请\s*)?(?:(?:帮我\s*)?(?:绘制|生成|画)(?:一片|一幅|一张|一个)?\s*|(?:draw|illustrate|create)\s+(?:an?\s+)?)/iu, "")
    .replace(/\s+in\s+(?:portrait|landscape) (?:canvas|orientation)$/iu, "")
    .trim();
  const truncate = (value: string, limit: number) => Array.from(value.trim().replace(/\s+/gu, " ")).slice(0, limit).join("").trimEnd();
  const shortTitle = truncate(title, 32);
  const next = Array.from(title)[32];
  // Prefer a complete last word when shortening a spaced Latin title.
  const suggestion = next && /[a-z]/i.test(next) && /[a-z]$/i.test(shortTitle)
    ? shortTitle.replace(/\s+[^ ]+$/u, "") : shortTitle;
  const name = explicitName ? truncate(explicitName, 80) : suggestion || untitled;

  // Parse pixel dimensions only when labeled as such or followed by units,
  // so an instruction to draw a 3x4 grid does not become a 3x4 pixel canvas.
  const size = labelValue(sizeLabel);
  const pixels = size?.match(/^(\d{1,5})\s*[x×*]\s*(\d{1,5})(?:\s*(?:px|像素))?(?:[。.]|$)/iu)
    ?? brief.match(/(?:^|[^\d])(\d{1,5})\s*[x×*]\s*(\d{1,5})\s*(?:px\b|像素)/iu);
  let width = "640", height = "400";
  if (pixels) [, width, height] = pixels;
  else if (/(?:^|[^\d])9\s*[:：]\s*16(?!\d)/u.test(size ?? brief)) [width, height] = ["360", "640"];
  else if (/(?:^|[^\d])16\s*[:：]\s*9(?!\d)/u.test(size ?? brief)) [width, height] = ["640", "360"];
  else if (/(?:^|[^\d])1\s*[:：]\s*1(?!\d)/u.test(size ?? brief) || /方形画布|square canvas/iu.test(size ?? brief)) [width, height] = ["640", "640"];
  else if (/竖版|竖屏|portrait (?:canvas|orientation)/iu.test(size ?? brief)) [width, height] = ["400", "640"];

  const marks = labelValue(markLabel) ?? clauses.flatMap(part => naturalMark.exec(part)?.[1] ?? []).join(", ");
  return { name, width, height, marks };
}
