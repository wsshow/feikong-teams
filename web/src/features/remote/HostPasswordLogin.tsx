import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { post } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { errorMessage } from "@/lib/errors";
import { encodeBytes, VaultKey } from "./ProbeVault";
import { connectionError, type ProbeResult } from "./connection-result";

export function HostPasswordLogin({ id, username, saveHost, connection, mode, needsUnlock, passwordHosts = [], onSaved, onConnected }: {
  id?: string;
  mode?: "saved" | "agent" | "vault";
  needsUnlock?: boolean;
  passwordHosts?: {id:string;address:string}[];
  username?: string;
  onConnected: (id: string) => void;
  saveHost?: (form: HTMLFormElement) => Promise<string | undefined>;
  connection?: ReactNode;
  onSaved?: () => void;
}) {
  const [key, setKey] = useState<Uint8Array>();
  useEffect(() => () => { key?.fill(0); }, [key]);
  const active = useRef<AbortController | null>(null);
  const [busy, setBusy] = useState(false);
  const [targetKey, setTargetKey] = useState("");
  const [jumpKeys, setJumpKeys] = useState(new Map<string, string>());
  const [challenge, setChallenge] = useState<{id:string;fingerprint:string}>();

  const [error, setError] = useState("");
  useEffect(() => () => active.current?.abort(), []);

  async function login(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const submitter = (event.nativeEvent as SubmitEvent).submitter as HTMLButtonElement | null;
    const saveOnly = submitter?.value === "save";
    if (active.current || (!saveOnly && !window.isSecureContext)) return;
    const form = event.currentTarget;
    const password = form.elements.namedItem("password") as HTMLInputElement;
    const loginUser = (form.elements.namedItem("username") as HTMLInputElement | null)?.value;
    const controller = new AbortController();
    active.current = controller;
    setBusy(true);
    setError("");
    const bytes = new TextEncoder().encode(saveOnly || mode ? "" : password.value);
    try {
      const hostId = id || await saveHost?.(form);
      if (!hostId || controller.signal.aborted) return;
      if (saveOnly) { if (password) password.value = ""; onSaved?.(); return; }
      const jumpLogins = Object.fromEntries(passwordHosts.map(host => {
        const field = (name:string) => (form.elements.namedItem(name) as HTMLInputElement).value;
        const secret = new TextEncoder().encode(field("password-" + host.id));
        try {
          return [host.id, {
            address: host.address,
            username: field("username-" + host.id),
            password: encodeBytes(secret),
            host_key: jumpKeys.get(host.id) || "",
          }];
        } finally {
          secret.fill(0);
        }
      }));
      const result = await post<ProbeResult>(`/api/fkteams/remote/admin/hosts/${encodeURIComponent(hostId)}/password-login`, {
        ...(mode ? { mode } : {
          username: loginUser,
          password: encodeBytes(bytes),
          host_key: targetKey,
          remember: (form.elements.namedItem("remember") as HTMLInputElement).checked,
        }),
        connect_files: true,
        jump_logins: passwordHosts.length ? jumpLogins : undefined,
        vault_key: needsUnlock && key ? encodeBytes(key) : undefined,
      }, { signal: controller.signal });
      if (controller.signal.aborted) return;
      const step = result.prefix?.find(hop => hop.status !== "verified") || result.targets.find(target => target.id === hostId);
      if (step?.status === "host_key_required" && step.offered_host_key) {
        const fingerprint = step.offered_host_key;
        setChallenge({id:step.id, fingerprint});
        if (step.id === hostId) setTargetKey(fingerprint);
        else setJumpKeys(prev => new Map(prev).set(step.id, fingerprint));
      } else if (step?.id === hostId && step.status === "verified") {
        if(password) password.value = "";
        setChallenge(undefined);
        onConnected(hostId);
      } else {
        setError(connectionError(result));
      }
    } catch (cause) {
      if (!controller.signal.aborted) setError(errorMessage(cause));
    } finally {
      bytes.fill(0);
      active.current = null;
      if (!controller.signal.aborted) setBusy(false);
    }
  }

  return <form className="space-y-4" onSubmit={login} onChange={() => setError("")}>
    {connection}
    {needsUnlock && window.isSecureContext && <VaultKey unlocked={!!key} select={setKey}/>}
    {window.isSecureContext ? !mode && <fieldset disabled={busy} className={"grid gap-3 sm:grid-cols-2" + (connection ? " border-t pt-4" : "")}>
      <legend className="sr-only">密码登录</legend>
      <div className="sm:col-span-2"><h3 className="font-medium">目标主机登录</h3></div>
      <label className="grid gap-1 text-sm">用户名<Input name="username" required maxLength={255} defaultValue={username} autoComplete="off" /></label>
      <label className="grid gap-1 text-sm">密码<Input name="password" type="password" required maxLength={4096} autoComplete="off" /></label>
      <label className="flex items-center gap-2 text-sm sm:col-span-2"><input name="remember" type="checkbox"/>记住此服务器的登录</label>
    </fieldset> : <p className="text-sm text-muted-foreground">请通过 HTTPS 或本机回环地址打开非空小队，以使用 SSH 密码登录。</p>}
    {window.isSecureContext && passwordHosts.map(host=><fieldset key={host.id} disabled={busy} className="grid gap-3 sm:grid-cols-2">
      <legend className="mb-2 text-sm font-medium">跳板机登录 · {host.id}</legend>
      <label className="grid gap-1 text-sm">用户名<Input required name={"username-"+host.id} maxLength={255} autoComplete="off"/></label>
      <label className="grid gap-1 text-sm">密码<Input required type="password" name={"password-"+host.id} maxLength={4096} autoComplete="off"/></label>
    </fieldset>)}
    {challenge && <div role="status" className="space-y-1 rounded-md border bg-muted/30 p-3 text-sm">
      <p className="font-medium">首次连接，请核对主机指纹 · {challenge.id}</p>
      <code className="break-all">{challenge.fingerprint}</code>
      <p>与服务器控制台或管理员提供的指纹一致后，再继续登录。</p>
    </div>}
    <div className="flex flex-wrap gap-2">
      {window.isSecureContext && <Button type="submit" disabled={busy || (needsUnlock && !key)}>{busy ? "正在处理…" : challenge ? "已核对指纹，连接服务器" : id ? "连接服务器" : "保存并连接"}</Button>}
      {!id && <Button type="submit" value="save" formNoValidate variant={window.isSecureContext ? "outline" : "default"} disabled={busy}>仅保存连接</Button>}
    </div>
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
  </form>;
}
