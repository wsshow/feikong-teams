import { useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { jobRequest } from "./job-request";
import { post } from "@/api/client";

interface Template {id:string;workspace:string;path:string;version:string;timeout:number}
interface Step {job:Template;after:number[]}
export function BatchJobs({templates,refresh}:{templates:Template[];refresh:()=>void}) {
  const [steps,setSteps]=useState<Step[]>([]);
  const [selected,setSelected]=useState("");
  const [stop,setStop]=useState(false);
  const [busy,setBusy]=useState(false);
  const [message,setMessage]=useState("");
  const retry=useRef({body:"",key:""});
  async function submit(){
    const body=JSON.stringify({steps:steps.map(({job,after})=>({workspace:job.workspace,path:job.path,version:job.version,timeout:job.timeout,after})),stop_on_failure:stop});
    setBusy(true);
    try{retry.current=jobRequest(retry.current,body);await post("/api/fkteams/remote/jobs/batch",{...JSON.parse(body),key:retry.current.key});setSteps([]);retry.current.body="";setMessage("批次已提交");refresh();}
    catch(e){setMessage(e instanceof Error?e.message:String(e));}
    finally{setBusy(false);}
  }
  if(!templates.length)return null;
  return <details className="rounded border p-2"><summary>编排批量核验</summary>
    <fieldset disabled={busy} className="mt-2 grid gap-2">
      <label>从已有核验选择步骤 <select className="rounded border bg-background" value={selected} onChange={e=>setSelected(e.target.value)}>
        <option value="">请选择</option>{templates.map(j=><option key={j.id} value={j.id}>{j.workspace} / {j.path} · {j.version.slice(0,8)}</option>)}
      </select></label>
      <Button variant="outline" disabled={!selected || steps.length>=32} onClick={()=>{
        const job=templates.find(j=>j.id===selected);if(job)setSteps([...steps,{job,after:[]}]);
      }}>添加步骤</Button>
      {steps.map(({job,after},i)=><fieldset className="rounded border p-2" key={i}><legend>步骤 {i+1} · {job.workspace} / {job.path}</legend>
        {steps.slice(0,i).map((_,j)=><label className="mr-3 inline-flex gap-1" key={j}>
          <input type="checkbox" checked={after.includes(j)} onChange={e=>setSteps(steps.map((s,k)=>k!==i?s:{...s,after:e.target.checked?[...after,j]:after.filter(x=>x!==j)}))}/>等待步骤 {j+1}
        </label>)}
      </fieldset>)}
      {steps.length>0 && <Button variant="outline" onClick={()=>setSteps(steps.slice(0,-1))}>移除最后一步</Button>}
      <label><input type="checkbox" checked={stop} onChange={e=>setStop(e.target.checked)}/> 任一步骤失败后停止派发</label>
      <Button disabled={!steps.length} onClick={()=>void submit()}>提交批次</Button>
      {message && <p role="status">{message}</p>}
    </fieldset>
  </details>;
}
