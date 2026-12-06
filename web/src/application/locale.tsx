import { createContext, useContext, useEffect, useState, type ReactNode } from "react";

export const locales = ["en-US", "zh-CN"] as const;
export type Locale = typeof locales[number];
const localeKey = "loreframe.locale";
const en = {
  language: "Language", english: "English", chinese: "中文",
  appearance: "Appearance", system: "system", light: "light", dark: "dark", resolvedTheme: "Resolved theme",
  navigation: "Application navigation", gallery: "Play gallery", studio: "Studio",
  assets: "Assets", preferences: "Preferences", createStory: "Create a story",
  backToStories: "Back to stories", shelfHeadline: "Every story is a new world.",
  shelfIntro: "Explore a story, meet its characters, or create your own.",
  studioHeadline: "Turn an idea into a world.",
  studioIntro: "Create characters, shape scenes, and make a story your own.",
  storyShelf: "Story collection", playSaved: "Play saved", savedStory: "Saved story",
  myStories: "My stories", editStory: "Continue editing",
  startStory: "Start a story", systemCatalog: "System library", readOnlyCatalog: "Browse the included artwork. This library is read-only.",
  loadingAssets: "Loading bundled artwork…", emptyAssets: "No bundled artwork is available.",
  catalogFailed: "Could not load the system library.", manualCreateIntro: "Give your first character a voice and set the scene with an opening message.",
  leaveCreate: "Leave without saving the story you are working on?",
  waitCreate: "Resolve the pending or unknown creation before leaving.",
  savedWorks: "Saved works", chooseWork: "Choose a saved work to play.",
  loadingWorks: "Loading saved works…", emptyWorks: "No saved works yet.",
  enterStudio: "Open Studio", moreWorks: "Load more works", worksFailed: "Could not load saved works.",
  play: "Play", loadingWork: "Loading saved work…", workFailed: "Could not load this work.",
  startFailed: "Could not load the latest saved revision.", start: "Start", restart: "Restart",
  preparing: "Checking the latest saved revision…", savedRevision: "Saved revision",
  retry: "Retry", notFound: "Page not found", retryClose: "Retry close",
  cleanupFailed: "The session may still be alive on the server.",
  leaveRisk: "Session creation may have succeeded. Without its ID, it may remain allocated until idle expiry. Leave this entry?",
  leavePlay: "Leave and close the active session?",
  leaveStudio: "Save or discard your edits before leaving Studio.",
  playEntry: "Play entry", starting: "Starting play session…", retryRequest: "Retry the same request",
  closePlay: "Close play session", playSession: "Play session", dialogueSession: "dialogue session",
};
type Copy = { [Key in keyof typeof en]: string };
const zh: Copy = {
  language: "语言", english: "English", chinese: "中文",
  appearance: "外观", system: "跟随系统", light: "浅色", dark: "深色", resolvedTheme: "当前主题",
  navigation: "应用导航", gallery: "玩家作品库", studio: "创作者工作台",
  assets: "素材", preferences: "偏好设置", createStory: "创建故事",
  backToStories: "返回作品库", shelfHeadline: "每个故事，都是一个新世界。",
  shelfIntro: "探索故事，认识角色，或者创作自己的作品。",
  studioHeadline: "把一个想法变成一个世界。",
  studioIntro: "塑造角色，搭建场景，创作属于你的故事。",
  storyShelf: "作品集", playSaved: "试玩已保存版本", savedStory: "已保存故事",
  myStories: "我的故事", editStory: "继续编辑",
  startStory: "开启一个故事", systemCatalog: "系统素材库", readOnlyCatalog: "浏览内置素材。此素材库只读。",
  loadingAssets: "正在加载内置素材…", emptyAssets: "没有可用的内置素材。",
  catalogFailed: "无法加载系统素材库。", manualCreateIntro: "设定第一位角色，再用一段开场白开启故事。",
  leaveCreate: "确定离开并放弃尚未保存的故事内容吗？",
  waitCreate: "请先处理正在创建或结果未知的请求，再离开。",
  savedWorks: "已保存作品", chooseWork: "选择一部已保存作品开始游玩。",
  loadingWorks: "正在加载作品…", emptyWorks: "还没有已保存的作品。",
  enterStudio: "打开创作者工作台", moreWorks: "加载更多作品", worksFailed: "无法加载作品列表。",
  play: "游玩", loadingWork: "正在加载作品…", workFailed: "无法加载此作品。",
  startFailed: "无法加载最新的已保存版本。", start: "开始", restart: "重新开始",
  preparing: "正在检查最新保存的版本…", savedRevision: "已保存版本",
  retry: "重试", notFound: "找不到页面", retryClose: "重试关闭",
  cleanupFailed: "会话可能仍在服务器上运行。",
  leaveRisk: "会话可能已经创建成功。没有会话 ID 时可能要等到空闲后才会释放。确定离开吗？",
  leavePlay: "确定离开并关闭当前会话吗？",
  leaveStudio: "离开创作者工作台前，请保存或丢弃未保存的编辑。",
  playEntry: "试玩入口", starting: "正在创建游玩会话…", retryRequest: "重试同一请求",
  closePlay: "关闭游玩会话", playSession: "游玩会话", dialogueSession: "对话会话",
};

export function resolveLocale(saved: string | null, languages: readonly string[]): Locale {
  if (saved === "en-US" || saved === "zh-CN") return saved;
  for (const candidate of languages) {
    const lang = candidate.toLowerCase().split("-")[0];
    if (lang === "zh") return "zh-CN";
    if (lang === "en") return "en-US";
  }
  return "en-US";
}
const Context = createContext({ locale: "en-US" as Locale, copy: en, select: (_locale: Locale) => {} });

export function LocaleProvider({ children }: { children: ReactNode }) {
  const [locale, setLocale] = useState(() => {
    let saved = null;
    try { saved = window.localStorage.getItem(localeKey); } catch { /* Storage can be disabled. */ }
    return resolveLocale(saved, navigator.languages?.length ? navigator.languages : [navigator.language]);
  });
  useEffect(() => {
    document.documentElement.lang = locale;
  }, [locale]);
  const select = (next: Locale) => {
    setLocale(next);
    try { window.localStorage.setItem(localeKey, next); } catch { /* Keep the in-memory preference. */ }
  };
  return <Context.Provider value={{ locale, copy: locale === "zh-CN" ? zh : en, select }}>{children}</Context.Provider>;
}
export const useLocale = () => useContext(Context);
