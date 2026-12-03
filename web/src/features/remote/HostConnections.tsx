import { useEffect, useState, type ReactNode } from "react";
import { Plus, Server } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Choice, Disclosure } from "./RemoteControls";
import { HostPasswordLogin } from "./HostPasswordLogin";

interface Host { id: string; address: string }
export function HostConnections<T extends Host>({hosts, add, username, settings, initialHost, connectedHosts, onConnected, disconnect, routedHosts, addWorkspace}: {
  hosts: T[];
  initialHost: string;
  connectedHosts: string[];
  routedHosts: string[];
  onConnected: (host:string) => void;
  disconnect: (host:string) => void;
  addWorkspace: (id: string) => void;
  add: (id: string, address: string) => Promise<boolean>;
  username: (host: T) => string | undefined;
  settings: (host: T) => ReactNode;
}) {
  const [selection, setSelection] = useState(hosts.find(h => h.id === initialHost)?.id ?? hosts[0]?.id ?? "");
  // 新建后保留同一份登录表单，以便首次核对指纹时接着完成验证。
  const [editorKey, setEditorKey] = useState(0);
  const [returnTo, setReturnTo] = useState("");
  const current = hosts.find(h => h.id === selection);
  function choose(id: string) {
    setSelection(id);
    setEditorKey(key => key + 1);
  }

  useEffect(() => {
    if (selection && !current) {
      setSelection(hosts[0]?.id ?? "");
      setEditorKey(key => key + 1);
    }
  }, [selection, current, hosts]);

  async function saveHost(form: HTMLFormElement) {
    const data = new FormData(form);
    const address = String(data.get("address")).trim();
    const port = String(data.get("port")).trim();
    const alias = String(data.get("id")).trim();
    const bracketed = address.startsWith("[") && address.endsWith("]");
    const host = bracketed ? address.slice(1, -1) : address;
    if (!host || /[\s/@?#\[\]]/.test(host) || (host.includes(":") && host.split(":").length < 3)) {
      throw new Error("请填写服务器的域名或 IP 地址，端口单独填写。");
    }
    if (!/^\d+$/.test(port) || Number(port) < 1 || Number(port) > 65535) throw new Error("端口须为 1 至 65535 的整数。");
    const endpoint = (host.includes(":") ? "[" + host + "]" : host) + ":" + port;
    const generated = host.replace(/[^a-zA-Z0-9._-]+/g, "-").replace(/^[^a-zA-Z0-9]+/, "").slice(0, 120) || "server";
    let id = alias || generated;
    for (let suffix = 2; !alias && hosts.some(h => h.id === id); suffix++) id = generated + "-" + suffix;
    if (!/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/.test(id)) throw new Error("连接标识须以字母或数字开头，可包含点、下划线或短横线，最长 128 个字符。");
    if (!await add(id, endpoint)) return;
    setSelection(id);
    return id;
  }

  return <div className="space-y-4">
    {current && <div className="flex flex-wrap items-end gap-2"><div className="min-w-40 flex-1">
      <Choice label="已保存的连接" value={current.id} options={hosts.map(h => h.id)} labels={Object.fromEntries(hosts.map(h => [h.id, h.id + " · " + h.address]))} onChange={choose}/>
    </div><Button type="button" variant="outline" onClick={() => { setReturnTo(current.id); choose(""); }}><Plus className="size-4"/>新建连接</Button></div>}
    {current && routedHosts.includes(current.id) ? <p className="rounded-xl border p-4 text-sm">此服务器使用已保存的跳板路线。可在下方配置 SSH 密钥。</p>
      : current && connectedHosts.includes(current.id) ? <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border p-4">
        <p role="status" className="flex items-center gap-2 font-medium"><Server className="size-4 text-primary"/>服务器已连接</p>
        <Button type="button" size="sm" variant="outline" onClick={() => disconnect(current.id)}>断开连接</Button>
      </div> : <HostPasswordLogin onConnected={onConnected} key={editorKey} id={current?.id} username={current && username(current)} saveHost={saveHost}
      onCancel={!current && hosts.length ? () => choose(hosts.find(h => h.id === returnTo)?.id ?? hosts[0].id) : undefined}
      connection={current ? undefined : <div className="space-y-3">
        <h3 className="flex items-center gap-2 font-medium"><Server className="size-4 text-primary"/>新建 SSH 连接</h3>
        <div className="grid grid-cols-[minmax(0,1fr)_5rem] gap-3">
          <label className="grid gap-1 text-sm">地址<Input name="address" required placeholder="域名或 IP 地址" autoCapitalize="none" spellCheck={false}/></label>
          <label className="grid gap-1 text-sm">端口<Input name="port" type="number" min={1} max={65535} required defaultValue="22"/></label>
        </div>
        <label className="grid gap-1 text-sm">连接标识（可选）<Input name="id" maxLength={128} placeholder="默认使用服务器地址"/></label>
      </div>}/>}
    {current && <Button type="button" onClick={() => addWorkspace(current.id)}>用此服务器添加工作空间</Button>}
    {current && <Disclosure key={current.id} title="高级连接设置"><p className="mb-3 text-sm text-muted-foreground">后台作业、智能体和跳板路线使用这里的 SSH 密钥。</p>{settings(current)}</Disclosure>}
  </div>;
}
