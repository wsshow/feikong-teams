import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { terminalContext } from "./terminal-context";
import type { TerminalInfo } from "./terminal-api";

test("assistant mode opens the conversation composer without collecting the screen in advance", async () => {
  const dom = new JSDOM("<!doctype html><div id='root'></div>");
  const previous = Object.fromEntries(
    ["window", "document", "fetch", "IS_REACT_ACT_ENVIRONMENT"].map((key) => [
      key,
      Reflect.get(globalThis, key),
    ]),
  );
  const decisions: { path: string; body: string }[] = [];
  Object.assign(globalThis, {
    fetch: async (path: string, init: RequestInit) => {
      if (init.method === "POST") decisions.push({ path, body: String(init.body) });
      if (path.endsWith("/stream/start")) return Response.json({ code: 0, data: { session_id: "task" } });
      return Response.json({ code: 0, data: { view: { items: [] }, status: "processing" } });
    },
    window: dom.window,
    document: dom.window.document,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  const node = dom.window.document.getElementById("root")!;
  const root = createRoot(node);
  const terminal: TerminalInfo = {
    id: "a",
    name: "Shell 1",
    host: "app",
    user: "ops",
    started: 1,
    ended: false,
    integrated: true,
    ready: false,
  };
  try {
    const { TerminalAssistant } = await import("./TerminalAssistant");
    let captures = 0;
    const screen = {
      current: () => {
        captures++;
        return "ops@app:/srv$ pwd";
      },
    };
    const render = (info: TerminalInfo) =>
      act(async () =>
        root.render(
          <TerminalAssistant
            info={info}
            readScreen={screen}
            focused={false}
            collapsed={false}
            onCollapse={() => {}}
            onPending={() => {}}
          />,
        ),
      );
    await render({ ...terminal, ready: true, control: "handoff" });
    expect(node.querySelectorAll("textarea").length).toBe(1);
    expect(node.querySelector("[aria-label='助手指令']")).not.toBeNull();
    expect(node.querySelector("input[type=checkbox]")).toBeNull();
    expect(node.querySelector<HTMLButtonElement>("button[type=submit]")?.disabled).toBe(true);
    expect(captures).toBe(0);
    const field = node.querySelector("textarea")!;
    Object.assign(field, { attachEvent() {}, detachEvent() {} });
    async function type(value: string) {
      await act(async () => {
        field.focus();
        Object.getOwnPropertyDescriptor(dom.window.HTMLTextAreaElement.prototype, "value")!.set!.call(field, value);
        field.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
        field.dispatchEvent(new dom.window.KeyboardEvent("keyup", { key: "t", bubbles: true }));
      });
    }
    const send = () => act(async () => node.querySelector<HTMLButtonElement>("button[type=submit]")!.click());
    await type("检查状态");
    await send();
    expect(decisions.shift()?.path).toBe("/api/fkteams/stream/start");
    expect(captures).toBe(1);
    expect(node.querySelector("textarea")).toBe(field);
    await type("只看服务");
    const command = "pwd\nprintf '<sample>'";
    await render({ ...terminal, control: "handoff", task: "task", proposal: { id: "proposal-1", command } });
    expect(node.querySelector("textarea")).toBe(field);
    expect(field.value).toBe("只看服务");
    await send();
    expect(decisions.shift()).toEqual({
      path: "/api/fkteams/stream/steer", body: JSON.stringify({ session_id: "task", message: "只看服务" }),
    });
    expect(field.value).toBe("");
    expect(captures).toBe(1);
    const review = node.querySelector("[aria-label='待执行命令']")!;
    expect(review.querySelector("pre")?.textContent).toBe(command);
    expect(review.querySelector("code")?.textContent).toBe("ops@app");
    await act(async () =>
      [...review.querySelectorAll("button")].find((btn) => btn.textContent === "执行")!.click(),
    );
    expect(decisions).toEqual([
      {
        path: "/api/fkteams/remote/admin/hosts/app/terminals/a/proposals/proposal-1",
        body: '{"execute":true}',
      },
    ]);
    await type("下一条草稿");
    await act(async () => node.querySelector<HTMLButtonElement>("[aria-label='停止助手']")!.click());
    expect(decisions.at(-1)?.path).toBe("/api/fkteams/stream/stop/task");
    await render({ ...terminal, ready: true, control: "handoff", last_task: "task" });
    expect(node.querySelector("textarea")).toBe(field);
    expect(field.value).toBe("下一条草稿");
    expect(node.querySelector("[aria-label='停止助手']")).toBeNull();
    await render(terminal);
    expect(node.querySelector("textarea")).toBeNull();
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, previous);
    dom.window.close();
  }
});

test("context retains a bounded UTF-8 tail including the current prompt", () => {
  const tail = terminalContext("old output" + "终端".repeat(3000) + "\nops@app$");
  expect(new TextEncoder().encode(tail).length).toBeLessThanOrEqual(4096);
  expect(tail.endsWith("\nops@app$")).toBe(true);
  expect(tail).not.toContain("old output");
  expect(tail).not.toContain("\uFFFD");
  expect(terminalContext("  ")).toBe("");
});
