import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { post } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { errorMessage } from "@/lib/errors";
import { encodeBytes } from "./ProbeVault";
import { probeStatusNames, type ProbeResult } from "./RouteReview";

export function HostPasswordLogin({ id, username, saveHost, connection, onCancel }: {
  id?: string;
  username?: string;
  saveHost: (form: HTMLFormElement) => Promise<string | undefined>;
  connection?: ReactNode;
  onCancel?: () => void;
}) {
  const active = useRef<AbortController | null>(null);
  const [busy, setBusy] = useState(false);
  const [offeredKey, setOfferedKey] = useState("");
  const [success, setSuccess] = useState(false);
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
    setSuccess(false);
    setError("");
    const bytes = new TextEncoder().encode(saveOnly ? "" : password.value);
    try {
      const hostId = id || await saveHost(form);
      if (!hostId || controller.signal.aborted) return;
      if (saveOnly) { if (password) password.value = ""; return; }
      const result = await post<ProbeResult>(`/api/fkteams/remote/admin/hosts/${encodeURIComponent(hostId)}/password-login`, {
        username: loginUser, password: encodeBytes(bytes), host_key: offeredKey,
      }, { signal: controller.signal });
      if (controller.signal.aborted) return;
      const step = result.targets.find(target => target.id === hostId);
      const status = step?.status;
      if (status === "host_key_required" && step?.offered_host_key) {
        setOfferedKey(step.offered_host_key);
      } else if (status === "verified") {
        password.value = "";
        setOfferedKey("");
        setSuccess(true);
      } else {
        setError(probeStatusNames[status || ""] || "未能确认 SSH 登录，请重试。");
      }
    } catch (cause) {
      if (!controller.signal.aborted) setError(errorMessage(cause));
    } finally {
      bytes.fill(0);
      active.current = null;
      if (!controller.signal.aborted) setBusy(false);
    }
  }

  return <form className="space-y-4 rounded-xl border p-4" onSubmit={login} onChange={() => { setError(""); setSuccess(false); }}>
    {connection}
    {window.isSecureContext ? <fieldset disabled={busy} className={"grid gap-3 sm:grid-cols-2" + (connection ? " border-t pt-4" : "")}>
      <legend className="sr-only">密码登录</legend>
      <div className="sm:col-span-2"><h3 className="font-medium">密码登录</h3><p className="text-sm text-muted-foreground">使用服务器上的账号测试连接，密码仅用于本次验证。</p></div>
      <label className="grid gap-1 text-sm">用户名<Input name="username" required maxLength={255} defaultValue={username} autoComplete="off" /></label>
      <label className="grid gap-1 text-sm">密码<Input name="password" type="password" required maxLength={4096} autoComplete="off" /></label>
      {offeredKey && <div role="status" className="space-y-1 rounded-md border bg-muted/30 p-3 text-sm sm:col-span-2">
        <p className="font-medium">首次连接，请核对主机指纹</p>
        <code className="block break-all">{offeredKey}</code>
        <p className="text-muted-foreground">与服务器控制台或管理员提供的指纹一致后，再继续登录。</p>
      </div>}
    </fieldset> : <p className="text-sm text-muted-foreground">请通过 HTTPS 或本机回环地址打开非空小队，以使用 SSH 密码登录。</p>}
    <div className="flex flex-wrap gap-2">
      {window.isSecureContext && <Button type="submit" disabled={busy}>{busy ? "正在处理…" : offeredKey ? "已核对指纹，验证登录" : id ? "测试登录" : "保存并测试登录"}</Button>}
      {!id && <Button type="submit" value="save" formNoValidate variant={window.isSecureContext ? "outline" : "default"} disabled={busy}>仅保存连接</Button>}
      {onCancel && <Button type="button" variant="ghost" disabled={busy} onClick={onCancel}>取消</Button>}
    </div>
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
    {success && <p role="status" className="text-sm">SSH 密码登录成功，本次验证连接已关闭。</p>}
  </form>;
}
