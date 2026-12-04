import { useState } from "react";
import { Plus, Search, Server, Settings2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { HostPasswordLogin } from "./HostPasswordLogin";

interface Host { id: string; address: string }
function parseEndpoint(data: FormData) {
  const address = String(data.get("address")).trim();
  const port = String(data.get("port")).trim();
  const bracketed = address.startsWith("[") && address.endsWith("]");
  const host = bracketed ? address.slice(1, -1) : address;
  if (!host || /[\s/@?#\[\]]/.test(host) || (host.includes(":") && host.split(":").length < 3)) {
    throw new Error("请填写服务器的域名或 IP 地址，端口单独填写。");
  }
  if (!/^\d+$/.test(port) || Number(port) < 1 || Number(port) > 65535) throw new Error("端口须为 1 至 65535 的整数。");
  const endpoint = (host.includes(":") ? "[" + host + "]" : host) + ":" + port;
  return {host, endpoint};
}

function AddressFields({address = "",port = "22"}: {address?:string;port?:string}) {
  return <div className="grid grid-cols-[minmax(0,1fr)_5rem] gap-3">
    <label className="grid gap-1 text-sm">地址<Input name="address" defaultValue={address} required placeholder="域名或 IP 地址" autoCapitalize="none" spellCheck={false}/></label>
    <label className="grid gap-1 text-sm">端口<Input name="port" inputMode="numeric" maxLength={5} required defaultValue={port}/></label>
  </div>;
}

export function EditConnection({host, save}: {host:Host; save:(address:string)=>Promise<void>}) {
  const [error, setError] = useState("");
  const separator = host.address.lastIndexOf(":");
  return <form className="space-y-4" onSubmit={async e=>{
    e.preventDefault();
    setError("");
    try {
      const {endpoint} = parseEndpoint(new FormData(e.currentTarget));
      await save(endpoint);
    } catch(cause) {
      setError(cause instanceof Error ? cause.message : "地址无效");
    }
  }}>
    <AddressFields address={host.address.slice(0,separator).replace(/^\[|\]$/g,"")} port={host.address.slice(separator+1)}/>
    <p className="text-sm text-muted-foreground">更改地址后，关联的工作空间将使用新地址，已有连接会断开。</p>
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
    <Button type="submit">保存连接</Button>
  </form>;
}

export function NewConnection({hosts, add, onSaved, onConnected}: {
  hosts: Host[];
  add: (id: string, address: string) => Promise<boolean>;
  onSaved: () => void;
  onConnected: (id: string) => void;
}) {
  const [saved,setSaved] = useState("");
  async function saveHost(form: HTMLFormElement) {
    const data = new FormData(form);
    const {host, endpoint} = parseEndpoint(data);
    const alias = String(data.get("id")).trim();
    const generated = host.replace(/[^a-zA-Z0-9._-]+/g, "-").replace(/^[^a-zA-Z0-9]+/, "").slice(0, 120) || "server";
    let id = alias || generated;
    for (let suffix = 2; !alias && hosts.some(h => h.id === id); suffix++) id = generated + "-" + suffix;
    if (!/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/.test(id)) throw new Error("连接标识须以字母或数字开头，可包含点、下划线或短横线，最长 128 个字符。");
    if (!await add(id, endpoint)) return;
    setSaved(id);
    return id;
  }

  return <HostPasswordLogin id={saved || undefined} onSaved={onSaved} onConnected={onConnected} saveHost={saveHost}
    connection={saved ? <p className="font-medium">{saved}</p> : <div className="grid gap-3">
      <AddressFields/>
      <label className="grid gap-1 text-sm">连接标识（可选）<Input name="id" maxLength={128} placeholder="默认使用服务器地址"/></label>
    </div>}/>;
}

export type HostAction = "浏览文件" | "连接" | "断开" | "编辑" | "工作空间" | "删除";
export function HostConnections({hosts, connected, workspaces, onAction, onOpen, onAdd, onSettings}: {
  hosts: Host[];
  connected: string[];
  workspaces: { id: string; host_id: string }[];
  onAction: (action:HostAction, host:string) => void;
  onOpen: (id:string) => void;
  onAdd: () => void;
  onSettings: () => void;
}) {
  const [filter,setFilter] = useState("");
  const query = filter.trim().toLowerCase();
  const matches = hosts.filter(h => (h.id + " " + h.address).toLowerCase().includes(query));
  return <section className="min-w-0 space-y-4" aria-label="已保存的 SSH 连接">
    <header className="flex flex-wrap items-center justify-between gap-3">
      <h2 className="text-lg font-semibold">已保存的连接</h2>
      <div className="flex flex-wrap gap-2">
        <Button variant="outline" onClick={onSettings}><Settings2 className="size-4"/>远程设置</Button>
        <Button onClick={onAdd}><Plus className="size-4"/>新建连接</Button>
      </div>
    </header>
    {hosts.length>0 && <label className="relative block max-w-sm"><Search aria-hidden="true" className="absolute left-3 top-2.5 size-4 text-muted-foreground"/>
      <Input aria-label="搜索 SSH 连接" placeholder="按名称或地址搜索" className="pl-9" value={filter} onChange={e=>setFilter(e.target.value)}/></label>}
    <div className="overflow-hidden rounded-lg border">
      <div aria-hidden="true" className="hidden grid-cols-[minmax(0,1.25fr)_minmax(0,1fr)_16rem] gap-4 border-b bg-muted/35 px-4 py-2 text-xs text-muted-foreground lg:grid"><span>连接 / 地址</span><span>文件</span><span>操作</span></div>
      <ul className="divide-y">{matches.map(host => {
        const live = connected.includes(host.id);
        const spaces = workspaces.filter(w => w.host_id === host.id);
        return <li key={host.id} aria-label={host.id} className="grid min-w-0 items-center gap-3 px-4 py-3 lg:grid-cols-[minmax(0,1.25fr)_minmax(0,1fr)_16rem]">
          <div className="flex min-w-0 items-center gap-3"><Server aria-hidden="true" className="size-5 shrink-0 text-muted-foreground"/>
            <div className="min-w-0"><div className="flex flex-wrap items-center gap-2"><strong className="break-all text-sm">{host.id}</strong>
              {live && <span className="text-xs text-primary">已连接</span>}</div><p className="break-all font-mono text-xs text-muted-foreground">{host.address}</p></div>
          </div>
          <div className="flex min-w-0 flex-wrap gap-x-3">{live && <Button size="sm" variant="secondary" onClick={()=>onAction("浏览文件",host.id)}>浏览文件</Button>}{spaces.map(w=><button type="button" className="min-h-8 break-all text-sm text-primary hover:underline" key={w.id} onClick={()=>onOpen(w.id)}>{w.id}</button>)}</div>
          <div className="flex flex-wrap gap-1">
            <Button size="sm" variant={live ? "outline" : "secondary"} onClick={()=>onAction(live ? "断开":"连接",host.id)}>{live ? "断开":"连接"}</Button>
            <Button size="sm" variant="ghost" onClick={()=>onAction("编辑",host.id)}>编辑</Button>
            <Button size="sm" variant="ghost" onClick={()=>onAction("工作空间",host.id)}>共享目录</Button>
            <Button size="sm" variant="ghost" className="text-destructive hover:text-destructive" onClick={()=>onAction("删除",host.id)}>删除</Button>
          </div>
        </li>;
      })}</ul>
      {!matches.length && <p role="status" className="px-4 py-8 text-center text-sm text-muted-foreground">{hosts.length ? "没有匹配的连接。" : "还没有保存的 SSH 连接。"}</p>}
    </div>
  </section>;
}
