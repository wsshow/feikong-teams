import { useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

import { CornerDownRight, Monitor, Plus } from "lucide-react";
import { CheckOption, Choice, Disclosure, type ConfirmAction } from "./RemoteControls";

export interface ReviewResult {
  valid: boolean;
  over_limit: boolean;
  steps: { id: string; issues: string[] }[];
}

const issues: Record<string, string> = {
  repeated_node: "节点或登记地址重复",
  unknown_host: "主机已不存在",
  missing_host_trust: "缺少有效的主机密钥指纹",
  revoked_credential: "签名凭证已撤销",
  missing_identity: "缺少有效的签名身份",
};

interface ProbeStep { id: string; status: string; offered_host_key?: string; reused?: boolean }
export interface ProbeResult { prefix: ProbeStep[]; targets: ProbeStep[] }
export const probeStatusNames: Record<string, string> = {
  capacity: "跳板连接已满，请稍后重试", verified: "指纹和登录均已验证", identity_unavailable: "登录凭证不可用",
  sftp_unavailable: "SSH 登录成功，但服务器未能打开 SFTP 文件服务。请检查服务器的 SFTP 配置。",
  unreachable: "无法到达该节点或转发被拒绝", authentication_failed: "SSH 握手或登录失败",
  host_trust_unavailable: "无法读取非空小队服务端的 known_hosts 文件",
  host_key_changed: "主机指纹不匹配", timeout: "验证超时", disconnected: "连接已断开",
  unconfirmed: "上游检查超时，当前状态待确认", invalidated: "上游断开，验证已失效", skipped: "未尝试",
};

export interface StoredRoute { id: string; revision: string; max_jumps: number; prefix: string[]; targets: string[] }

export function RouteReview({ hosts, review, probe, routes, save, remove, advanced, confirm }: {
  advanced: ReactNode;
  confirm: ConfirmAction;
  hosts: { id: string }[];
  routes: StoredRoute[];
  save: (r: StoredRoute) => Promise<boolean>;
  remove: (r: StoredRoute) => Promise<boolean>;
  probe: (prefix: string[], targets: string[], maxJumps: number, route?: StoredRoute) => Promise<ProbeResult | undefined>;
  review: (nodes: string[], maxJumps: number) => Promise<ReviewResult | undefined>;
}) {
  const [nodes, setNodes] = useState([""]);
  const [limit, setLimit] = useState("3");
  const [result, setResult] = useState<ReviewResult>();
  const [second, setSecond] = useState("");
  const [live, setLive] = useState<ProbeResult>();
  const [loaded,setLoaded]=useState<StoredRoute>();
  const [name,setName]=useState("");
  const [bindings,setBindings]=useState<string[]>([]);
  const validLimit = /^\d+$/.test(limit) && Number(limit) <= 32;
  const prefix=nodes.slice(0,-1);
  const targets=second ? [nodes[nodes.length-1],second] : nodes.slice(-1);
  const bound=[...new Set([...targets,...bindings])].filter(Boolean);
  const unsaved=loaded && (loaded.max_jumps!==Number(limit) || loaded.prefix.join("/")!==prefix.join("/") || targets.some(id=>!loaded.targets.includes(id)));
  function loadRoute(r?:StoredRoute) {
    setLoaded(r);setName(r?.id || "");setBindings(r?.targets || []);
    setLimit(String(r?.max_jumps ?? 3));setSecond("");
    update(r ? [...r.prefix,r.targets[0]] : [""]);
  }
  function update(next: string[]) {
    setLive(undefined);
    if (next.includes(second)) setSecond("");
    setNodes(next);
    setResult(undefined);
  }
  return <form className="space-y-3" onSubmit={async e => {
    e.preventDefault();
    setResult(undefined);
    setLive(undefined);
    setResult(await review(nodes, Number(limit)));
  }}>
    {routes.length > 0 && <Choice label="已保存路线" options={["", ...routes.map(r => r.id)]} labels={{"": "新建路线"}} value={loaded?.id || ""} onChange={id => loadRoute(routes.find(r => r.id === id))}/>}
    <div className="space-y-3 rounded-xl border p-4">
      <div className="flex items-center gap-2 text-sm font-medium"><Monitor className="size-4 text-primary"/>非空小队服务器</div>
      {nodes.map((id, i) => <div key={i} className="flex items-end gap-2">
        <CornerDownRight aria-hidden="true" className="mb-2 size-4 shrink-0 text-muted-foreground"/>
        <div className="min-w-0 flex-1"><Choice label={i === nodes.length - 1 ? "目标主机" : "跳板 " + (i + 1)} options={["", ...hosts.map(h => h.id)]} labels={{"": "选择主机"}} value={id} onChange={value => update(nodes.map((n,j) => j === i ? value : n))}/></div>
        {i < nodes.length - 1 && <Button type="button" variant="ghost" aria-label={"移除跳板 " + (i+1)} onClick={() => update(nodes.filter((_,j) => j !== i))}>移除</Button>}
      </div>)}
      <Button type="button" variant="outline" disabled={nodes.length >= 33 || !hosts.length} onClick={() => update([...prefix, "", nodes[nodes.length-1]])}><Plus className="size-4"/>添加跳板</Button>
      {!hosts.length && <p className="text-sm text-muted-foreground">先在「SSH 连接」中添加服务器，再选择目标主机。</p>}
    </div>
    <Disclosure title="高级连接选项">
      <label className="grid max-w-xs gap-1 text-sm">最多允许的跳板数
        <Input type="number" value={limit} min={0} max={32} required onChange={e => { setLive(undefined); setLimit(e.target.value); setResult(undefined); }}/>
      </label>
      <Choice label="同时测试另一台主机" options={["", ...hosts.filter(h => !nodes.includes(h.id)).map(h => h.id)]} labels={{"": "仅测试目标主机"}} value={second} onChange={id => { setSecond(id); setLive(undefined); }}/>
      {advanced}
    </Disclosure>
    <Disclosure title="保存与管理路线">
      <label className="grid gap-1 text-sm">路线名称<Input name="routeName" value={name} disabled={!!loaded} onInput={e=>setName(e.currentTarget.value)} /></label>
      {hosts.some(h => !nodes.includes(h.id) && h.id !== second) && <fieldset><legend className="text-sm">可通过这条路线访问的其他目标</legend>
        {hosts.filter(h => !nodes.includes(h.id) && h.id !== second).map(h => <CheckOption key={h.id} label={h.id} checked={bindings.includes(h.id)}
          onChange={checked => setBindings(checked ? [...bindings, h.id] : bindings.filter(id => id !== h.id))}/>)}
      </fieldset>}
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="outline" disabled={!validLimit || !name || nodes.some(id=>!id) || !bound.length} onClick={async()=>{
          if(await save({id:name,revision:loaded?.revision || "",max_jumps:Number(limit),prefix,targets:bound.filter(id=>!prefix.includes(id))})) loadRoute();
        }}>保存路线</Button>
        {loaded && <Button type="button" variant="outline" onClick={async()=>{if(await confirm("删除路线", `删除路线 ${loaded.id} 及其目标绑定？`) && await remove(loaded)) loadRoute();}}>删除路线</Button>}
      </div>
    </Disclosure>
    {!validLimit && <p role="alert" className="text-sm text-destructive">请在高级连接选项中将最多允许的跳板数设为 0 至 32 的整数。</p>}
    {unsaved && <p role="status" className="text-sm">请先保存已修改的路线，再载入新版本实连。</p>}
    <div className="flex flex-wrap gap-2">
    <Button type="button" disabled={!validLimit || !!unsaved || nodes.some(id => !id) || new Set(nodes).size !== nodes.length || nodes.includes(second) || nodes.length-1 > Number(limit)}
      onClick={async () => {
        setLive(undefined);
        setResult(undefined);
        setLive(await probe(prefix, targets, Number(limit), loaded));
      }}>测试连接</Button>
    <Button type="submit" variant="outline" disabled={!validLimit || nodes.some(id => !id)}>检查路线配置</Button>
    </div>
    {live && <div role="status"><h3 className="font-medium">本次实连结果</h3>
      <ul className="text-sm">{[...live.prefix,...live.targets].map((step,i) => <li key={step.id}>
        {i < live.prefix.length ? "跳板" : "目标"} {step.id} · {probeStatusNames[step.status] || step.status}{step.reused && "（复用已认证跳板）"}
      </li>)}</ul>
    </div>}
    {result && <div role="status" className="space-y-2">
      <p>{result.valid ? "目录配置检查通过，连通性尚未验证。" : "配置检查未通过。"}</p>
      {result.over_limit && <p>中间跳板数超过本次上限。</p>}
      <ol className="list-inside list-decimal text-sm">{result.steps.map((s,i) => <li key={i}>{s.id} · {s.issues.length ? s.issues.map(key => issues[key] || key).join("，") : "配置齐全"}</li>)}</ol>
    </div>}
  </form>;
}
