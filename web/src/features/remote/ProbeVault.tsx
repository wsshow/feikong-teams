import { useLayoutEffect, useRef, useState, type FormEvent } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

export interface VaultProfile { host_id: string; username: string; host_key: string; kind: string; revision: string; host_algorithm?: string }
export function encodeBytes(data: Uint8Array) { return btoa(String.fromCharCode(...data)); }

export function VaultKey({ unlocked, select }: { unlocked: boolean; select: (key?: Uint8Array) => void }) {
  const [error,setError] = useState("");
  const selection = useRef(0);
  useLayoutEffect(() => () => { selection.current++; }, []);
  function generate() {
    const key = crypto.getRandomValues(new Uint8Array(32));
    const url = URL.createObjectURL(new Blob([key]));
    const link = document.createElement("a");
    link.href = url;
    link.download = "fkteams-ssh-vault.key";
    link.click();
    setTimeout(() => URL.revokeObjectURL(url),1000);
    key.fill(0);
  }
  return <div className="space-y-2">
    <h3 className="font-medium">托管凭证解锁文件</h3>
    <p className="text-sm text-muted-foreground">同一实例的托管凭证共用一个解锁文件。首次使用时下载并单独备份；若丢失，须移除全部托管凭证后重新录入。</p>
    <div className="flex flex-wrap gap-2">
      <Button variant="outline" type="button" onClick={generate}>生成并下载新解锁文件</Button>
      {unlocked && <Button variant="outline" type="button" onClick={() => { selection.current++; select(); }}>卸载解锁文件</Button>}
    </div>
    <label className="grid gap-1 text-sm">选择已保存的解锁文件
      <Input type="file" onChange={async e => {
        const file=e.target.files?.[0]; e.target.value="";
        if (!file) return;
        const version = ++selection.current;
        setError("");
        try {
          if(file.size!==32) throw new Error();
          const bytes = new Uint8Array(await file.arrayBuffer());
          if (selection.current === version) select(bytes); else bytes.fill(0);
        } catch {if (selection.current !== version) return; select();setError("无法读取解锁文件，请选择页面生成的 32 字节文件。");}
      }}/>
    </label>
    <p role="status" className="text-sm">{error || (unlocked ? "解锁文件已载入本页" : "尚未载入解锁文件")}</p>
  </div>;
}

interface Props {
  hosts: {id:string}[]; profiles: VaultProfile[]; vaultKey?: Uint8Array;
  mutate: (path:string,method:string,body:unknown, prepare?: (signal: AbortSignal) => Promise<unknown>) => Promise<boolean>;
}
export function ProbeVault({hosts,profiles,vaultKey,mutate}:Props) {
  const [host,setHost]=useState("");
  const [kind,setKind]=useState("password");
  const [error,setError]=useState("");
  const profile=profiles.find(p => p.host_id===host);
  const generation = useRef(0);
  useLayoutEffect(() => () => { generation.current++; }, [vaultKey, host, profile?.revision]);
  async function save(e:FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if(!vaultKey) return;
    const form=e.currentTarget;
    const data=new FormData(form);
    const encode=(name:string)=>encodeBytes(new TextEncoder().encode(String(data.get(name)||"")));
    setError("");
    if(!window.isSecureContext){setError("请通过 HTTPS 或本机回环地址打开管理页面。");return;}
    const version = generation.current;
    const saved = await mutate(`vault/${encodeURIComponent(host)}`, "PUT", undefined, async signal => {
      let secret: string;
      if (kind === "private_key") {
        const file = data.get("private_key") as File;
        if (!file?.size || file.size > 32768) throw new Error("请选择不超过 32 KiB 的私钥文件。");
        const bytes = new Uint8Array(await file.arrayBuffer());
        try {
          signal.throwIfAborted();
          if (version !== generation.current) throw new Error("凭证输入已取消");
          secret = encodeBytes(bytes);
        } finally { bytes.fill(0); }
      } else { secret = encode("password"); }
      return {username:data.get("username"),host_key:data.get("host_key"),host_algorithm:data.get("host_algorithm"),kind,
        revision:profile?.revision || "",vault_key:encodeBytes(vaultKey),secret,passphrase:encode("passphrase")};
    });
    if (saved) form.reset();
  }
  return <div className="space-y-3">
    <h3 className="font-medium">主机实连凭证</h3>
    <label className="grid gap-1 text-sm">选择托管主机
      <select className="min-h-11 rounded-md border bg-background px-2" value={host} onChange={e=>{setHost(e.target.value);setError("");setKind(profiles.find(p=>p.host_id===e.target.value)?.kind||"password");}}>
        <option value="">选择主机</option>{hosts.map(h=><option key={h.id} value={h.id}>{h.id}{profiles.some(p=>p.host_id===h.id) && " · 已托管"}</option>)}
      </select>
    </label>
    {host && <form key={host+String(profile?.revision)} onSubmit={save} className="grid gap-3 rounded-lg border p-3 sm:grid-cols-2">
      <label className="grid gap-1 text-sm">实连登录名<Input required name="username" defaultValue={profile?.username} autoComplete="off"/></label>
      <label className="grid gap-1 text-sm">已独立核对的主机指纹<Input required name="host_key" defaultValue={profile?.host_key} placeholder="SHA256:…"/></label>
      <label className="grid gap-1 text-sm">主机公钥算法<select name="host_algorithm" defaultValue={profile?.host_algorithm || ""} className="min-h-11 rounded-md border bg-background px-2">
        <option value="">自动（优先 Ed25519）</option><option value="ed25519">Ed25519</option><option value="rsa">RSA / SHA-2</option><option value="ecdsa">ECDSA</option>
      </select></label>
      <label className="grid gap-1 text-sm">认证方式<select value={kind} className="min-h-11 rounded-md border bg-background px-2" onChange={e=>setKind(e.target.value)}>
        <option value="password">密码</option><option value="private_key">私钥文件</option>
      </select></label>
      {kind==="password" ? <label className="grid gap-1 text-sm">登录密码<Input required maxLength={4096} name="password" autoComplete="new-password" type="password"/></label> :
        <><label className="grid gap-1 text-sm">私钥文件<Input type="file" required name="private_key"/></label>
        <label className="grid gap-1 text-sm">私钥口令（如有）<Input type="password" name="passphrase" autoComplete="new-password"/></label></>}
      <Button type="submit" disabled={!vaultKey}>{profile ? "轮换托管凭证" : "加密保存凭证"}</Button>
      {profile && <Button type="button" variant="outline" onClick={()=>{if(window.confirm("移除托管凭证并中止相关实连？后续实连将使用主机配置的 SSH Agent 身份。")) void mutate(`vault/${encodeURIComponent(host)}/remove`,"POST",{revision:profile.revision});}}>移除托管凭证</Button>}
    </form>}
    {error && <p role="alert" className="text-sm">{error}</p>}
  </div>;
}
