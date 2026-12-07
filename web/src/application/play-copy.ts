import { useCallback } from "react";
import { useLocale } from "./locale";

type Fields = Record<string, string | number>;
export type PlayText = (key: string, fields?: Fields) => string;
const zh: Readonly<Record<string, string>> = {
  "Back to stories": "返回作品库",
  "The story collection": "故事合集",
  "A world of stories awaits.": "在故事里，遇见一个新世界。",
  "Choose a story, meet its characters and discover what happens next.": "选择一部作品，与角色交谈，探索接下来会发生什么。",
  "Saved stories · Play at your own pace": "已保存作品 · 按自己的节奏游玩",
  "Explore stories": "探索故事",
  "How to play": "如何游玩",
  "Open Creator Studio": "打开创作者工作台",
  "Choose a saved story.": "选择一部已保存作品。",
  "Talk to characters and explore scenes.": "和角色交谈，探索场景。",
  "Make choices and see the consequences.": "作出选择，看看接下来会发生什么。",
  "Interactive story": "互动故事",
  "Play story": "游玩故事",
  "Start a new session from this saved revision.": "从这个已保存版本开启新会话。",
  "Close this session and start a new one from this saved revision?": "关闭此会话，并从这个已保存版本重新开始吗？",
  "The saved version response did not match the selected version.": "返回的保存版本与所选版本不一致。",
  "Start a new session from the latest saved revision.": "从最新保存的版本开启新会话。",
  "Reading room": "故事会话",
  "Playing a saved version.": "正在游玩已保存版本。",
  "Session details": "会话诊断详情",
  "Story scene": "故事场景",
  "Character conversation": "角色对话",
  "Interactive player": "互动玩家",
  "Message to character": "发给角色的消息",
  "Send to character": "发送给角色",
  "Talk to the character…": "和角色聊聊……",
  "Conversation": "对话",
  "Conversation and game events": "对话和游戏事件",
  "No conversation yet. The controller supplies the feed.": "还没有对话。",
  "No committed conversation or events.": "还没有已确认的对话或事件。",
  "You:": "你：",
  "Character:": "角色：",
  "Game:": "游戏：",
  "Moved to {id}.": "已移动到 {id}。",
  "Action completed.": "操作已完成。",
  "Updating play session…": "正在更新游玩会话…",
  "The session is busy. Refresh after the active operation finishes.": "会话正忙。请等当前操作完成后刷新。",
  "This session is no longer available. Close this entry to start fresh.": "此会话已不可用。请关闭后重新开始。",
  "The server did not admit the previous request. Retry it explicitly or continue without replaying.": "服务器未接受上一请求。你可以明确重试，或不重放直接继续。",
  "The server reported a capacity limit. Retrying the same request may return a recorded refusal.": "服务器已达到容量上限。重试同一请求可能会返回已记录的拒绝。",
  "The server reported a capacity limit. Refresh to check whether the reply was committed.": "服务器已达到容量上限。请刷新检查回复是否已提交。",
  "The request succeeded. Waiting to confirm it in the committed feed.": "请求已成功，正在等待已提交记录确认。",
  "The previous outcome is unknown. Checking the same request may start it if it was never admitted.": "上一次结果未知。如果请求从未被接受，检查同一请求可能会启动它。",
  "Refresh play session": "刷新游玩会话",
  "Check the same play request": "检查同一个游玩请求",
  "Retry the same play operation": "重试同一个游玩操作",
  "Continue without replaying": "不重放，直接继续",
  "Close this session and start a new one from the latest saved revision?": "关闭此会话，并从最新保存版本重新开始吗？",
  "Game state": "游戏状态",
  "Page {page}, state {sequence}": "页面 {page}，状态 {sequence}",
  "Local dialogue inspection": "本地对话诊断",
  "Load dialogue traces": "加载对话追踪",
  "Loading traces…": "正在加载追踪…",
  "Provider request capture is disabled.": "未启用模型请求记录。",
  "No recorded dialogue turns.": "还没有已记录的对话轮次。",
  "Run {id} at state {seq}": "运行 {id}，状态 {seq}",
  "Worldbook matches: {ids}": "世界设定匹配：{ids}",
  "none": "无",
  "matched": "匹配",
  "not matched": "未匹配",
  "Additional reasons were not retained.": "没有保留更多原因。",
  "No provider requests captured.": "没有记录到模型请求。",
  "Outgoing request {number} for {id}": "运行 {id} 的第 {number} 个出站请求",
  "Request body unavailable.": "无法读取请求正文。",
  "Cannot render this page:": "无法渲染此页面：",
  "unsupported layout": "不支持的布局",
  "Image unavailable": "图片不可用",
  "Scene background unavailable. Positioned elements are hidden until the background can be displayed.": "场景背景不可用。背景可显示前，定位元素会保持隐藏。",
  "Scene background failed to load. Positioned elements are hidden until the background can be displayed.": "场景背景加载失败。背景可显示前，定位元素会保持隐藏。",
  "Loading scene background…": "正在加载场景背景…",
  "The play-session response was lost. Retry with the same request to replay the created session.": "游玩会话响应丢失。请重试同一请求以找回已创建的会话。",
  "The returned play session does not match the requested work and saved revision.": "返回的游玩会话与请求的作品或已保存版本不符。",
  "Play session creation may have succeeded. Without its ID, the session may remain allocated until idle expiry. Abandon this play entry?": "游玩会话可能已创建。若未收到会话 ID，它可能一直占用资源直至空闲过期。要放弃此次进入吗？",
  "Could not close the play session:": "无法关闭游玩会话：",
  "Try closing again.": "请尝试再次关闭。",
  "The server returned an inconsistent play session snapshot.": "服务器返回的游玩会话状态不一致。",
  "The server returned traces for a different dialogue session.": "服务器返回了另一个对话会话的追踪。",
  "The reply could not be retained.": "无法保留回复。",
  "The operation outcome is not confirmed.": "操作结果尚未确认。",
  "Refresh failed:": "刷新失败：",
  session_not_found: "找不到会话",
  session_expired: "会话已过期",
  session_closed: "会话已关闭",
  busy: "会话正忙",
  capacity_exceeded: "服务器容量已满",
  model_failed: "模型请求失败",
  execution_failed: "执行失败",
  stale_state: "游戏状态已变化",
  outcome_unavailable: "操作结果暂不可用",
  cleanup_failed: "会话清理失败",
  not_found: "找不到资源",
  invalid_request: "请求无效",
  revision_not_found: "找不到版本",
  invalid_element: "元素无效",
  invalid_action: "操作无效",
  action_not_allowed: "当前无法执行此操作",
  idempotency_conflict: "请求标识已用于不同的操作",
  invalid_input: "输入无效",
  request_too_large: "请求过大",
  context_too_large: "上下文过长",
  model_timeout: "模型请求超时",
  context_build_failed: "无法准备对话上下文",
  method_not_allowed: "请求方法不受支持",
};

export function usePlayText(): PlayText {
  const { locale } = useLocale();
  return useCallback((key, fields) => {
    const text = locale === "zh-CN" && Object.hasOwn(zh, key) ? zh[key] : key;
    return fields ? text.replace(/\{([A-Za-z]+)\}/g, (token, id: string) =>
      Object.hasOwn(fields, id) ? String(fields[id]) : token) : text;
  }, [locale]);
}

// Only known platform messages and typed codes are translated. Details
// from the provider/server, authored content and IDs are inserted verbatim.
export function playStatus(t: PlayText, message: string): string {
  const exact = t(message);
  if (exact !== message) return exact;
  const closePrefix = "Could not close the play session:";
  const closeSuffix = "Try closing again.";
  if (message.startsWith(closePrefix) && message.endsWith(closeSuffix)) {
    const detail = message.slice(closePrefix.length, -closeSuffix.length).trim();
    return `${t(closePrefix)} ${playStatus(t, detail)} ${t(closeSuffix)}`;
  }
  const typed = /^([a-z_]+): (.*)$/s.exec(message);
  if (typed && t(typed[1]) !== typed[1]) return `${t(typed[1])} (${typed[1]}): ${typed[2]}`;
  const refreshMarker = " Refresh failed: ";
  const refreshAt = message.indexOf(refreshMarker);
  if (refreshAt >= 0) {
    const initial = message.slice(0, refreshAt);
    if (Object.hasOwn(zh, initial)) {
      return `${t(initial)} ${t("Refresh failed:")} ${playStatus(t, message.slice(refreshAt + refreshMarker.length))}`;
    }
  }
  return message;
}
