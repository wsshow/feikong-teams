import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { installDialogStub } from "@/test/dialog";
import { DirectoryBrowser } from "./DirectoryBrowser";

test("only a confirmed missing workspace root offers creation, and cancel leaves it missing", async () => {
  const dom = new JSDOM("<div id='app'></div>", {url: "http://localhost/remote"});
  installDialogStub(dom);
  const originals = Object.fromEntries(["window", "document", "fetch", "IS_REACT_ACT_ENVIRONMENT"].map(k => [k, Reflect.get(globalThis, k)]));
  const target = {id: "docs", host_id: "server", root: "/srv/docs", address: "server.example:22"};
  const writes: unknown[] = [];
  let status = 502;
  let code = "unavailable";
  let observed = target;
  let created = false;
  Object.assign(globalThis, {
    window: dom.window, document: dom.window.document, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (path: string, init: RequestInit) => {
      if (init.method === "POST") {
        writes.push([path, JSON.parse(String(init.body))]);
        created = true;
        return Response.json({code: 0, data: null});
      }
      if (created) return Response.json({code: 0, data: {entries: []}});
      return Response.json({code: 1, error_code: code, message: "目录读取失败", data: observed}, {status});
    },
  });
  const container = dom.window.document.getElementById("app")!;
  const root = createRoot(container);
  const refresh = () => container.querySelector<HTMLButtonElement>('[aria-label="刷新目录内容"]')!.click();
  const button = (name: string) => [...container.querySelectorAll("button")].find(b => b.textContent === name)!;
  try {
    await act(async () => root.render(<DirectoryBrowser workspace={target.id} root={target.root} host={target.host_id} selected="" connectionRevision={0} onSelect={() => {}}/>));
    for (const [httpStatus, errorCode] of [[502, "unavailable"], [403, "forbidden"], [404, "not_found"]] as const) {
      status = httpStatus;
      code = errorCode;
      await act(async () => refresh());
      expect(container.querySelector("dialog")).toBeNull();
    }
    code = "workspace_root_missing";
    observed = {...target, root: "/previous"};
    await act(async () => refresh());
    expect(container.querySelector("dialog")).toBeNull();
    observed = target;
    await act(async () => refresh());
    const dialog = container.querySelector("dialog[open]")!;
    expect(dialog.textContent).toContain(target.address);
    expect(dialog.textContent).toContain(target.root);
    await act(async () => button("取消").click());
    expect(container.querySelector("dialog")).toBeNull();
    expect(writes).toEqual([]);
    await act(async () => button("创建目录").click());
    await act(async () => { button("确认创建").click(); button("确认创建").click(); });
    expect(writes).toEqual([["/api/fkteams/remote/admin/workspaces/docs/root", target]]);
    expect(container.querySelector("dialog")).toBeNull();
    expect(container.textContent).toContain("此目录中没有可浏览的文件或文件夹");
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, originals);
    dom.window.close();
  }
});
