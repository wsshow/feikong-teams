import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { TerminalAssistant } from "./TerminalAssistant";
import type { TerminalInfo } from "./terminal-api";

test("handoff previews the shared screen and requires an empty integrated prompt", async () => {
  const dom = new JSDOM("<div id='root'></div>");
  const previous = Object.fromEntries(
    ["window", "document", "IS_REACT_ACT_ENVIRONMENT"].map((key) => [key, Reflect.get(globalThis, key)]),
  );
  Object.assign(globalThis, {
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
    await act(async () =>
      root.render(<TerminalAssistant info={terminal} screen="ops@app:/srv$ pwd" onPending={() => {}} />),
    );
    expect(node.textContent).toContain("空提示符");
    expect(node.querySelector<HTMLInputElement>("input[type=checkbox]")?.checked).toBe(true);
    expect(node.querySelector<HTMLTextAreaElement>("textarea[aria-label]")?.value).toContain("/srv");
    await act(async () => node.querySelector<HTMLInputElement>("input[type=checkbox]")!.click());
    expect(node.querySelector("textarea[aria-label]")).toBeNull();
    await act(async () =>
      root.render(
        <TerminalAssistant
          info={{ ...terminal, ready: true }}
          screen="ops@app:/srv$ pwd"
          onPending={() => {}}
        />,
      ),
    );
    expect(node.textContent).toContain("同一提示符");
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, previous);
    dom.window.close();
  }
});
