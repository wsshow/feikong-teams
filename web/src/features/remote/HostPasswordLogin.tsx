import { useEffect, useRef, useState, type FormEvent } from "react";
import { post } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { errorMessage } from "@/lib/errors";
import { encodeBytes } from "./ProbeVault";
import { probeStatusNames, type ProbeResult } from "./RouteReview";

export function HostPasswordLogin({ id, username }: { id: string; username?: string }) {
  const active = useRef<AbortController | null>(null);
  const [busy, setBusy] = useState(false);
  const [offeredKey, setOfferedKey] = useState("");
  const [success, setSuccess] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => () => active.current?.abort(), []);

  async function login(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (active.current || !window.isSecureContext) return;
    const form = event.currentTarget;
    const password = form.elements.namedItem("password") as HTMLInputElement;
    const data = new FormData(form);
    const controller = new AbortController();
    active.current = controller;
    setBusy(true);
    setSuccess(false);
    setError("");
    const bytes = new TextEncoder().encode(password.value);
    try {
      const result = await post<ProbeResult>(`/api/fkteams/remote/admin/hosts/${encodeURIComponent(id)}/password-login`, {
        username: data.get("username"), password: encodeBytes(bytes), host_key: offeredKey,
      }, { signal: controller.signal });
      if (controller.signal.aborted) return;
      const step = result.targets.find(target => target.id === id);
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

  if (!window.isSecureContext) return <p className="text-sm text-muted-foreground">请通过 HTTPS 或本机回环地址打开非空小队，以使用 SSH 密码登录。</p>;
  return <form className="space-y-3" onSubmit={login} onChange={() => { setError(""); setSuccess(false); }}>
    <fieldset disabled={busy} className="grid gap-3 sm:grid-cols-2">
      <label className="grid gap-1 text-sm">远端用户名<Input name="username" required maxLength={255} defaultValue={username} autoComplete="off" /></label>
      <label className="grid gap-1 text-sm">远端密码<Input name="password" type="password" required maxLength={4096} autoComplete="off" /></label>
      {offeredKey && <div role="status" className="space-y-1 rounded-md border bg-muted/30 p-3 text-sm sm:col-span-2">
        <p className="font-medium">首次连接，请核对主机指纹</p>
        <code className="block break-all">{offeredKey}</code>
        <p className="text-muted-foreground">与服务器控制台或管理员提供的指纹一致后，再继续登录。</p>
      </div>}
    </fieldset>
    <Button type="submit" disabled={busy}>{busy ? "正在验证…" : offeredKey ? "已核对指纹，验证登录" : "验证 SSH 登录"}</Button>
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
    {success && <p role="status" className="text-sm">SSH 密码登录成功，本次验证连接已关闭。</p>}
  </form>;
}
