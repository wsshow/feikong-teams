const sidebarOpenKey = "fk_sidebar_open";

export function readDesktopSidebarOpen() {
  try {
    return window.innerWidth >= 768 && localStorage.getItem(sidebarOpenKey) === "true";
  } catch {
    return false;
  }
}

export function saveDesktopSidebarOpen(open: boolean) {
  if (window.innerWidth < 768) return;
  try {
    localStorage.setItem(sidebarOpenKey, String(open));
  } catch {
    // 浏览器禁用存储时，侧栏仍可在当前页面切换。
  }
}

export function clearLegacyAuthStorage() {
  const legacyToken = localStorage.getItem("fk_token");
  if (!legacyToken) return;
  localStorage.removeItem("fk_token");
  document.cookie = "fk_token=; Path=/; Max-Age=0; SameSite=Lax";
}
