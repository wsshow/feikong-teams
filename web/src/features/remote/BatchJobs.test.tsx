import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { BatchJobs } from "./BatchJobs";

test("batch form submits two selected workspaces with an explicit predecessor", async () => {
  const dom=new JSDOM("<!doctype html><main></main>");
  const originals=Object.fromEntries(["window","document","fetch","IS_REACT_ACT_ENVIRONMENT"].map(k=>[k,Reflect.get(globalThis,k)]));
  const writes:unknown[]=[];
  Object.assign(globalThis,{window:dom.window,document:dom.window.document,IS_REACT_ACT_ENVIRONMENT:true,fetch:async(_:string,init:RequestInit)=>{
    writes.push(JSON.parse(String(init.body)));return Response.json({code:0,data:{id:"batch"}});
  }});
  const el=dom.window.document.querySelector("main")!,root=createRoot(el);
  const templates=["one","two"].map(id=>({id,workspace:id,path:"note",version:"a".repeat(64),timeout:10}));
  const click=async(label:string)=>{await act(async()=>[...el.querySelectorAll("button")].find(x=>x.textContent===label)!.click());};
  try{
    await act(async()=>root.render(<BatchJobs templates={templates} refresh={()=>{}}/>));
    await click("编排批量核验");
    for(const template of templates){
      await act(async()=>el.querySelector<HTMLButtonElement>('[role="combobox"]')!.click());
      await act(async()=>[...el.querySelectorAll<HTMLButtonElement>('[role="option"]')].find(b=>b.textContent?.startsWith(template.id))!.click());
      await click("添加步骤");
    }
    await click("等待步骤 1");
    await click("提交批次");
    expect(writes[0]).toMatchObject({steps:[{workspace:"one",after:[]},{workspace:"two",after:[0]}]});
  }finally{await act(async()=>root.unmount());Object.assign(globalThis,originals);dom.window.close();}
});
