import { useLocale } from "../locale";

const en = {
  generate: "Generate SVG", hide: "Hide generator", brief: "Drawing brief", review: "Review generation",
  confirm: "Confirm and generate", back: "Edit brief", destination: "Destination",
  local: "Shared library on this computer", story: "Private to this story",
  width: "Canvas width", height: "Canvas height", marks: "Named object marks (optional)",
  labels: "Separate names with commas, for example door, table. Up to 16 marks.",
  limits: "1–1600 px per side. The configured text model produces a simple vector illustration, not a photo.",
  consent: "Confirmation makes a model request. The image goes to this library; no story is edited.",
  active: "Generating…", inactive: "No image has been registered yet. Retry this request or cancel it.",
  unknown: "The result is unknown. Check its status before retrying.",
  missing: "No operation was found in this collection.", cancelled: "Generation cancelled.",
  invalid: "Check the name, brief, dimensions and object mark names.",
  unavailable: "No model is configured for generation.", quota: "The generation or library limit has been reached.",
  conflict: "This request ID has already been used for another action.",
  status: "Check status", retry: "Retry same generation", cancel: "Cancel generation",
  reference: "Generation ID", recover: "Recover by generation ID", recovered: "Generated image saved to the library.",
  other: "Start another", pending: "Generation still running. Check its status when ready.",
};
const zh: typeof en = {
  generate: "生成 SVG", hide: "收起生成表单", brief: "绘图需求", review: "检查生成请求",
  confirm: "确认并生成", back: "返回编辑", destination: "保存位置",
  local: "本机共享素材库", story: "仅此故事可用",
  width: "画布宽度", height: "画布高度", marks: "物体标记名称（可选）",
  labels: "用逗号分隔，例如：门、餐桌。最多 16 个标记。",
  limits: "单边 1–1600 像素。使用已配置的文本模型生成简单矢量插图，不生成照片。",
  consent: "确认后会调用模型。图片保存到所选素材库，不会编辑故事。",
  active: "正在生成…", inactive: "尚未保存图片。可以重试同一次生成，或取消。",
  unknown: "生成结果未知。请先查询状态再重试。",
  missing: "在当前素材库找不到这次生成。", cancelled: "已取消生成。",
  invalid: "请检查图片名称、绘图需求、画布尺寸和物体名称。",
  unavailable: "还没有配置可用于生成的模型。", quota: "生成次数或素材库容量已达上限。",
  conflict: "这次请求的 ID 已被其他操作使用。",
  status: "查询状态", retry: "重试同一次生成", cancel: "取消生成",
  reference: "生成 ID", recover: "按生成 ID 恢复", recovered: "生成的图片已保存到素材库。",
  other: "开始新的生成", pending: "生成仍在进行，可以稍后查询状态。",
};
export const useGenerationCopy = () => useLocale().locale === "zh-CN" ? zh : en;
