import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { Provider } from "react-redux";

test("a stale edit keeps its draft until the user compares and accepts a new base", async () => {
  const dom = new JSDOM("<!doctype html><div id='app'></div>", { url: "http://localhost/files" });
  const originals = Object.fromEntries(["window", "document", "location", "history", "localStorage", "fetch", "IS_REACT_ACT_ENVIRONMENT"].map(key => [key, Reflect.get(globalThis, key)]));
  const entry = { name: "note.txt", path: "note.txt" };
  const writes: { content: string; expected_version: string }[] = [];
  const ok = (data: unknown) => Response.json({ code: 0, data });
  Object.assign(globalThis, {
    window: dom.window, document: dom.window.document, location: dom.window.location, history: dom.window.history, localStorage: dom.window.localStorage, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (url: string, init: RequestInit) => {
      if (init.method === "PUT") {
        writes.push(JSON.parse(String(init.body)));
        if (writes.length === 1) return Response.json({ message: "文件已变更" }, { status: 409 });
        return ok({ ...entry, version: "published" });
      }
      if (url.includes("/content?")) return ok({ ...entry, version: writes.length ? "second" : "first", content: writes.length ? "server" : "original" });
      return ok([entry]);
    },
  });
  const container = dom.window.document.getElementById("app")!;
  const root = createRoot(container);
  const button = (label: string) => [...container.querySelectorAll("button")].find(el => el.textContent?.trim() === label)!;
  const click = async (label: string) => { await act(async () => button(label).click()); };
  try {
    const { store } = await import("@/app/store");
    const { FileManager } = await import("./FileManager");
    await act(async () => root.render(<Provider store={store}><FileManager /></Provider>));
    await click("note.txt");
    await click("编辑");
    const editor = container.querySelector("textarea")!;
    // React 在无浏览器的测试环境中使用键盘事件检测文本变更。
    Object.assign(editor, { attachEvent() {}, detachEvent() {} });
    await act(async () => {
      editor.focus();
      Object.getOwnPropertyDescriptor(dom.window.HTMLTextAreaElement.prototype, "value")!.set!.call(editor, "my draft");
      editor.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
      editor.dispatchEvent(new dom.window.KeyboardEvent("keyup", { key: "t", bubbles: true }));
    });
    await click("保存");
    expect(writes[0]).toMatchObject({ expected_version: "first", content: "my draft" });
    expect(button("保存").disabled).toBe(true);
    await click("对照最新内容");
    expect(container.querySelector("pre")?.textContent).toBe("server");
    expect(editor.value).toBe("my draft");
    await click("保留我的草稿，以此版本继续编辑");
    await click("保存");
    expect(writes[1]).toMatchObject({ expected_version: "second", content: "my draft" });
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, originals);
    dom.window.close();
  }
});
