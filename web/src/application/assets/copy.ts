import { useLocale } from "../locale";

const en = {
  system: "System library", shared: "Shared library", search: "Search assets", hideUpload: "Hide upload",
  upload: "Upload image", systemHelp: "Bundled images are read-only.", sharedHelp: "Uploaded images stay on this computer and can be reused across stories.",
  empty: "No images match this search.", failed: "Could not load the asset library.", loadMore: "Load more",
  all: "All", role: "Role", category: "Category", style: "Style", file: "Image file",
  name: "Image name", description: "Description", tags: "Tags (comma-separated)", aliases: "Other names (comma-separated)",
  background: "Scene background", object: "Object", avatar: "Avatar",
  limits: "PNG or JPEG, up to 8 MiB and 4 megapixels (4096 pixels per side).",
  annotate: "Mark objects (optional)", guidance: "Drag a box over an object and name it. A mark gives its location; it does not create a clickable area.",
  startMarking: "Draw a box", stopMarking: "Stop drawing",
  rectangle: "Add a box with coordinates", label: "Object name", remove: "Remove box", x: "Left", y: "Top", width: "Width", height: "Height",
  position: "Coordinates are fractions of the image, from 0 to 1.", preview: "Image to annotate", marks: "Object marks",
  invalidBox: "Use a unique name with letters, numbers, underscores or hyphens, and keep every box inside the image.",
  close: "Close details", copyId: "Copy asset ID", copied: "Asset ID copied.",
  copyFailed: "Could not copy. You can select the ID above.", loadingImage: "Loading image details…", imageFailed: "Could not preview this image.",
  uploading: "Uploading…", uploaded: "Image added to Shared library.", pending: "The upload result is unknown. Retry the same upload before leaving.",
  retryUpload: "Retry same upload", rejected: "Upload rejected. Check the image and fields.", size: "The image is too large.",
  conflict: "That upload ID is already in use. Submit a new upload.", quota: "The library or upload queue has reached its limit.",
  unsupported: "Choose a static PNG or JPEG image.", noMarks: "No objects marked.", retry: "Retry",
};
const zh: typeof en = {
  system: "系统素材库", shared: "共享素材库", search: "搜索素材", hideUpload: "收起上传",
  upload: "上传图片", systemHelp: "内置图片为只读。", sharedHelp: "上传的图片保存在本机，可在多个故事中复用。",
  empty: "没有符合条件的图片。", failed: "无法加载素材库。", loadMore: "加载更多",
  all: "全部", role: "用途", category: "类别", style: "风格", file: "图片文件",
  name: "图片名称", description: "描述", tags: "标签（逗号分隔）", aliases: "别名（逗号分隔）",
  background: "场景背景", object: "物体", avatar: "头像",
  limits: "支持 PNG 或 JPEG，最高 8 MiB、400 万像素，单边不超过 4096 像素。",
  annotate: "标记物体（可选）", guidance: "拖动框出物体，再给它命名。标记只记录位置，不会创建可点击热区。",
  startMarking: "绘制方框", stopMarking: "停止绘制",
  rectangle: "用坐标添加方框", label: "物体名称", remove: "移除方框", x: "左侧", y: "顶端", width: "宽", height: "高",
  position: "坐标是相对图片的比例，范围为 0 到 1。", preview: "待标记图片", marks: "物体标记",
  invalidBox: "请为每个框取不同的名字（字母、数字、下划线或连字符），并确保框位于图内。",
  close: "关闭详情", copyId: "复制素材 ID", copied: "已复制素材 ID。",
  copyFailed: "无法复制，可在上方手动选中 ID。", loadingImage: "正在加载图片详情…", imageFailed: "无法预览这张图片。",
  uploading: "正在上传…", uploaded: "图片已加入共享素材库。", pending: "上传结果未知。离开前请重试同一次上传。",
  retryUpload: "重试同一次上传", rejected: "上传未通过，请检查图片和输入字段。", size: "图片太大。",
  conflict: "该上传 ID 已被占用，请重新提交。", quota: "素材库容量或上传队列已达上限。",
  unsupported: "请选择静态 PNG 或 JPEG 图片。", noMarks: "没有物体标记。", retry: "重试",
};
export const useAssetCopy = () => useLocale().locale === "zh-CN" ? zh : en;
export const roles = ["background", "object", "avatar"] as const;
