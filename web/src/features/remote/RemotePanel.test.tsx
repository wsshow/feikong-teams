import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { authExpiredEvent } from "@/lib/auth-session";
import { RemotePanel } from "./RemotePanel";

test("expired authentication clears workspaces and discards pending responses", async () => {
  const dom = new JSDOM("<!doctype html><div id='app'></div>", { url: "http://localhost/remote" });
  const originals = Object.fromEntries(["window", "document", "fetch", "IS_REACT_ACT_ENVIRONMENT"].map((key) => [key, Reflect.get(globalThis, key)]));
  let answer!: (value: Response) => void;
  Object.assign(globalThis, {
    window: dom.window, document: dom.window.document, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: () => new Promise<Response>((resolve) => { answer = resolve; }),
  });
  const container = dom.window.document.getElementById("app")!;
  const root = createRoot(container);
  const reply = () => Response.json({ code: 0, data: [{ id: "one", host_id: "build", root: "/srv/docs" }] });
  try {
    await act(async () => root.render(<RemotePanel />));
    await act(async () => answer(reply()));
    expect(container.textContent).toContain("/srv/docs");
    await act(async () => container.querySelector("button")!.click());
    await act(async () => dom.window.dispatchEvent(new dom.window.Event(authExpiredEvent)));
    await act(async () => answer(reply()));
    expect(container.textContent).not.toContain("/srv/docs");
    expect(container.querySelector("[role=alert]")?.textContent).toContain("重新登录");
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, originals);
    dom.window.close();
  }
});
