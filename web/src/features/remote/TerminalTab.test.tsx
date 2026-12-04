import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { TerminalTab } from "./TerminalTab";

test("an inactive Shell tab can be renamed and closed in place", async () => {
  const dom = new JSDOM("<main></main>", { pretendToBeVisual: true });
  const originals = Object.fromEntries(
    ["window", "document", "fetch", "FormData", "requestAnimationFrame", "IS_REACT_ACT_ENVIRONMENT"]
      .map((key) => [key, Reflect.get(globalThis, key)]),
  );
  const info = { id: "second", host: "app", user: "ops", name: "Shell 2", started: 1, ended: false, ready: true, integrated: true };
  const writes: { path: string; method?: string; body?: string }[] = [];
  let selections = 0;
  let closed = 0;
  let name = "";
  Object.assign(globalThis, {
    window: dom.window,
    document: dom.window.document,
    FormData: dom.window.FormData,
    requestAnimationFrame: dom.window.requestAnimationFrame.bind(dom.window),
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (path: string, init: RequestInit) => {
      writes.push({ path, method: init.method, body: init.body as string });
      return Response.json({ code: 0, data: { ...info, name: "日志" } });
    },
  });
  const view = dom.window.document.querySelector("main")!;
  const root = createRoot(view);
  async function click(label: string) {
    const button = [...view.querySelectorAll("button")].find((item) => item.getAttribute("aria-label") === label || item.textContent === label)!;
    await act(async () => button.click());
  }
  try {
    const attachEvent = () => {};
    Object.assign(dom.window.HTMLElement.prototype, { attachEvent, detachEvent: attachEvent });
    await act(async () => root.render(<TerminalTab
      info={info} selected={false} split={false} showHost={false} status=""
      onSelect={() => { selections++; }} onClose={() => { closed++; }} onInfo={(updated) => { name = updated.name; }}
    />));
    await click("重命名 Shell 2");
    expect(view.querySelector("input")?.value).toBe("Shell 2");
    view.querySelector("input")!.value = "日志";
    await click("保存名称");
    expect(name).toBe("日志");
    await click("关闭 Shell 2");
    expect(view.querySelector("[aria-label='确认关闭 Shell 2']")).not.toBeNull();
    expect(writes).toHaveLength(1);
    await click("取消关闭");
    await click("关闭 Shell 2");
    await click("确认");
    const path = "/api/fkteams/remote/admin/hosts/app/terminals/second";
    expect(writes).toEqual([{ path, method: "PUT", body: '{"name":"日志"}' }, { path, method: "DELETE" }]);
    expect(selections).toBe(0);
    expect(closed).toBe(1);
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, originals);
    dom.window.close();
  }
});
