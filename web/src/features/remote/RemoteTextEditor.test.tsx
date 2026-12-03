import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { RemoteTextEditor } from "./RemoteTextEditor";

for (const status of [409, 502, 504]) test(`remote save response ${status} keeps the draft until the user accepts the new server version`, async () => {
  const dom = new JSDOM("<!doctype html><main></main>");
  const originals = Object.fromEntries(["window","document","fetch","IS_REACT_ACT_ENVIRONMENT"].map(k => [k, Reflect.get(globalThis,k)]));
  const writes: {content:string;expected_version:string}[] = [];
  Object.assign(globalThis,{window:dom.window,document:dom.window.document,IS_REACT_ACT_ENVIRONMENT:true,
    fetch: async (_:string, init:RequestInit) => {
      if (init.method === "PUT") {
        writes.push(JSON.parse(String(init.body)));
        if (writes.length === 1) return Response.json({message:"版本冲突"},{status});
      }
      return Response.json({code:0,data:{can_edit:true,content:writes.length ? "new" : "old",version:writes.length ? "v2" : "v1"}});
    }});
  const el=dom.window.document.querySelector("main")!;
  const root=createRoot(el);
  const click=async(label:string) => {await act(async()=>[...el.querySelectorAll("button")].find(b=>b.textContent===label)!.click());};
  try {
    await act(async()=>root.render(<RemoteTextEditor workspace="docs" path="note"/>));
    await click("打开文本");
    const input=el.querySelector("textarea")!;
    Object.assign(input,{attachEvent(){},detachEvent(){}});
    await act(async()=>{
      input.focus();
      Object.getOwnPropertyDescriptor(dom.window.HTMLTextAreaElement.prototype,"value")!.set!.call(input,"draft");
      input.dispatchEvent(new dom.window.Event("input",{bubbles:true}));
      input.dispatchEvent(new dom.window.KeyboardEvent("keyup",{key:"t",bubbles:true}));
    });
    await click("保存远端文本");await click("对照服务器最新内容");
    expect(el.querySelector("pre")?.textContent).toBe("new");
    expect(input.value).toBe("draft");
    await click("保留草稿，以此版本继续编辑");await click("保存远端文本");
    expect(writes.map(w=>[w.expected_version,w.content])).toEqual([["v1","draft"],["v2","draft"]]);
  } finally { await act(async()=>root.unmount());Object.assign(globalThis,originals);dom.window.close(); }
});
