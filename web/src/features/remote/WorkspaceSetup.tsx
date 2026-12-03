import { useState, type FormEvent } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Choice, Disclosure } from "./RemoteControls";

interface Workspace { id: string; host_id: string; root: string }
export function WorkspaceSetup({hosts, existing, preferredHost, create}: {
  hosts: {id: string}[];
  existing: Workspace[];
  preferredHost: string;
  create: (workspace: Workspace) => Promise<void>;
}) {
  const [selected, setSelected] = useState(preferredHost);
  const [error, setError] = useState("");
  const host = hosts.some(h => h.id === selected) ? selected : hosts[0].id;
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    const root = String(data.get("root")).trim();
    const customID = String(data.get("id") ?? "").trim();
    if (!root.startsWith("/") || /[\\\x00-\x1f\x7f]/.test(root) || root.split("/").some(p => p === "." || p === "..")) {
      setError("请填写服务器上的绝对目录，例如 /home/me/project。"); return;
    }
    const path = "/" + root.split("/").filter(Boolean).join("/");
    const base = (path.split("/").pop() || host).replace(/[^a-zA-Z0-9._-]+/g, "-").replace(/^[^a-zA-Z0-9]+/, "").slice(0, 120) || "workspace";
    let id = customID || base;
    for (let i = 2; !customID && existing.some(w => w.id === id); i++) id = base + "-" + i;
    if (!/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/.test(id)) { setError("自定义标识须以字母或数字开头，可包含点、下划线和短横线。"); return; }
    if (existing.some(w => w.id === id)) { setError("此标识已被使用，请更换或留空以自动生成。"); return; }
    await create({id, host_id: host, root: path});
  }
  return <form onSubmit={save} onChange={() => setError("")} className="space-y-3 rounded-xl border p-4">
    <h3 className="font-medium">添加远程目录</h3>
    {hosts.length > 1 ? <Choice label="服务器" options={hosts.map(h => h.id)} value={host} onChange={setSelected}/> : <p className="text-sm text-muted-foreground">服务器 · {host}</p>}
    <label className="grid gap-1 text-sm">目录路径<Input required name="root" placeholder="/home/me/project" autoCapitalize="none" spellCheck={false}/></label>
    <Disclosure title="自定义工作空间标识"><Input aria-label="工作空间标识" name="id" maxLength={128} placeholder="默认使用目录名"/></Disclosure>
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
    <div className="flex flex-wrap items-center gap-3"><Button type="submit">添加并打开</Button><span className="text-sm text-muted-foreground">自动为当前账号开启读取权限</span></div>
  </form>;
}
