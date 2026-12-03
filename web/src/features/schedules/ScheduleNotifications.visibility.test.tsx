import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { Provider } from "react-redux";
import { appActions, store } from "@/app/store";
import { ScheduleNotifications } from "./ScheduleNotifications";

test("notifications resume on return or login and discard responses after the page is hidden", async () => {
  const dom = new JSDOM("<main></main>", { pretendToBeVisual: true });
  const originals = Object.fromEntries(["window", "document", "fetch", "IS_REACT_ACT_ENVIRONMENT"].map(k => [k, Reflect.get(globalThis, k)]));
  const requests: { resolve: (response: Response) => void; signal: AbortSignal }[] = [];
  Object.assign(globalThis, { window: dom.window, document: dom.window.document, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: (_path: string, init: RequestInit) => new Promise<Response>(resolve => requests.push({ resolve, signal: init.signal! })),
  });
  const root = createRoot(document.querySelector("main")!);
  const expired = store.getState().app.authExpired;
  async function visible(value: boolean) {
    Object.defineProperty(document, "hidden", { configurable: true, value: !value });
    await act(async () => { document.dispatchEvent(new dom.window.Event("visibilitychange")); });
  }
  try {
    store.dispatch(appActions.setAuthExpired(false));
    await act(async () => root.render(<Provider store={store}><ScheduleNotifications /></Provider>));
    expect(requests).toHaveLength(1);
    await visible(false);
    expect(requests[0].signal.aborted).toBe(true);
    await act(async () => requests[0].resolve(Response.json({
      code: 0, data: { tasks: [{ id: "report", task: "日报", notification_pending: true, last_run_at: "today" }] },
    })));
    expect(requests).toHaveLength(1);
    await visible(true);
    expect(requests).toHaveLength(2);
    await act(async () => { store.dispatch(appActions.setAuthExpired(true)); });
    expect(requests[1].signal.aborted).toBe(true);
    await visible(false);
    await visible(true);
    expect(requests).toHaveLength(2);
    await act(async () => { store.dispatch(appActions.setAuthExpired(false)); });
    expect(requests).toHaveLength(3);
  } finally {
    await act(async () => root.unmount());
    for (const request of requests) request.resolve(Response.json({ code: 0, data: { tasks: [] } }));
    store.dispatch(appActions.setAuthExpired(expired));
    Object.assign(globalThis, originals);
    dom.window.close();
  }
});
