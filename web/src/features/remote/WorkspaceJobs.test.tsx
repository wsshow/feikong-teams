import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { WorkspaceJobs } from "./WorkspaceJobs";

test("an unconfirmed delivery remains visible until Web acknowledgement succeeds", async () => {
  const dom = new JSDOM("<!doctype html><main></main>");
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
    await act(async()=>root.render(<WorkspaceJobs/>));await click("工作空间作业");
    await click("确认收件");
    expect(el.querySelector("[role=alert]")?.textContent).toContain("连接中断");
    await click("确认收件");
    expect(attempts).toBe(2);
    expect(el.querySelector("[aria-label=完成通知]")).toBeNull();
  } finally {await act(async()=>root.unmount());Object.assign(globalThis,originals);dom.window.close();}
});
