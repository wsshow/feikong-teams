import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { WorkspaceJobs } from "./WorkspaceJobs";

test("an unconfirmed delivery remains visible until Web acknowledgement succeeds", async () => {
  const dom = new JSDOM("<!doctype html><main></main>", { pretendToBeVisual: true });
  const originals = Object.fromEntries(["window", "document", "fetch", "IS_REACT_ACT_ENVIRONMENT"].map(k => [k, Reflect.get(globalThis,k)]));
  let attempts = 0;
  Object.assign(globalThis, {window:dom.window,document:dom.window.document,IS_REACT_ACT_ENVIRONMENT:true,
    fetch: async (url:string,init:RequestInit) => {
      if (init.method === "POST") {
        expect(url).toBe("/api/fkteams/remote/jobs/events/saved/ack");
        if (++attempts === 1) return Response.json({message:"连接中断"},{status:503});
      }
      const item = {job:"saved",workspace:"reports",path:"note",state:"succeeded"};
      return Response.json({code:0,data:url.endsWith("/events") && attempts < 2 ? [item] : []});
    }});
  const el = dom.window.document.querySelector("main")!;
  const root = createRoot(el);
  const click = async (label:string) => {await act(async () => [...el.querySelectorAll("button")].find(b => b.textContent===label)!.click());};
  try {
    await act(async()=>root.render(<WorkspaceJobs/>));
    await click("确认收件");
    expect(el.querySelector("[role=alert]")?.textContent).toContain("连接中断");
    await click("确认收件");
    expect(attempts).toBe(2);
    expect(el.querySelector("[aria-label=完成通知]")).toBeNull();
  } finally {await act(async()=>root.unmount());Object.assign(globalThis,originals);dom.window.close();}
});

test("job polling follows visible active work and reads the final inbox before stopping", async () => {
  const dom = new JSDOM("<main></main>", { pretendToBeVisual: true });
  const originals = Object.fromEntries(["window", "document", "fetch", "IS_REACT_ACT_ENVIRONMENT"].map(k => [k, Reflect.get(globalThis, k)]));
  const timers = new Map<number, () => void>();
  let timerID = 0;
  dom.window.setTimeout = (callback, delay) => {
    expect(delay).toBe(2500);
    timers.set(++timerID, callback as () => void);
    return timerID;
  };
  dom.window.clearTimeout = (id) => { if (id !== undefined) timers.delete(id); };
  const calls: string[] = [];
  let state = "";
  const job = { id: "check", workspace: "docs", path: "note", version: "1", timeout: 10 };
  Object.assign(globalThis, { window: dom.window, document: dom.window.document, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (path: string) => {
      calls.push(path.split("/").pop()!);
      const data = path.endsWith("/events") ? (state === "succeeded" ? [{ ...job, job: job.id, state }] : [])
        : (state ? [{ ...job, state }] : []);
      return Response.json({ code: 0, data });
    },
  });
  const root = createRoot(document.querySelector("main")!);
  async function visible(value: boolean) {
    Object.defineProperty(document, "hidden", { configurable: true, value: !value });
    await act(async () => { document.dispatchEvent(new dom.window.Event("visibilitychange")); });
  }
  async function tick() {
    expect(timers.size).toBe(1);
    const [id, callback] = [...timers][0];
    timers.delete(id);
    await act(async () => callback());
  }
  try {
    await visible(false);
    await act(async () => root.render(<WorkspaceJobs />));
    expect(calls).toEqual([]);
    await visible(true);
    expect(calls).toEqual(["jobs", "events"]);
    expect(timers.size).toBe(0);

    state = "queued";
    await act(async () => root.render(<WorkspaceJobs refreshKey={1} />));
    expect(timers.size).toBe(1);
    await visible(false);
    expect(timers.size).toBe(0);
    expect(calls.length).toBe(4);
    await visible(true);
    for (state of ["running", "cancelling", "succeeded"]) await tick();
    expect(timers.size).toBe(0);
    expect(calls.slice(-2)).toEqual(["jobs", "events"]);
    expect(document.querySelector("[aria-label=完成通知]")?.textContent).toContain("版本一致");
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, originals);
    dom.window.close();
  }
});
