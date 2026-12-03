import { useEffect, useState } from "react";
import { APIError, request } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Panel, PanelBody } from "@/components/ui/panel";
import { authExpiredEvent } from "@/lib/auth-session";
import { errorMessage } from "@/lib/errors";

type Provider = "weixin" | "copilot";
interface LoginState { state: string; user_code?: string; qr_image?: string }
const labels: Record<string,string> = {
  inactive: "尚未连接", connected: "已连接", pending: "等待授权",
  scanned: "已扫码，请在微信中确认", starting: "正在请求二维码", expired: "二维码已过期，正在更新", failed: "登录失败",
};

export function IntegrationLogin({provider}: {provider: Provider}) {
  const [open, setOpen] = useState(false);
  const [status, setStatus] = useState<LoginState>();
  const [error, setError] = useState("");
  const [busy,setBusy] = useState(false);
  const [intent,setIntent] = useState<"status" | "start" | "logout">("status");
  const [revision,reload] = useState(0);
  const weixin = provider === "weixin";
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    function expire() {
      controller.abort(); setOpen(false); setStatus(undefined); setError(""); setIntent("status");
    }
    window.addEventListener(authExpiredEvent,expire);
    async function read(action: string) {
      const check = action === "check";
      if (!check) setBusy(true);
      try {
        const suffix = action === "start" || check ? `/${action}` : "";
        const method = action === "logout" ? "DELETE" : suffix ? "POST" : "GET";
        const next = await request<LoginState>(`/api/fkteams/integration-login/${provider}${suffix}`, {
          method, signal: controller.signal, cache: "no-store", authFailure: "ignore",
        });
        if (controller.signal.aborted) return;
        setStatus(next); setError("");
        if (weixin && ["inactive","starting","pending","scanned","expired"].includes(next.state)) {
          timer=setTimeout(() => void read("status"),3000);
        } else if (!weixin && next.state === "pending") {
          timer=setTimeout(() => void read("check"),5000);
        }
      } catch(cause) {
        if (controller.signal.aborted) return;
        if (cause instanceof APIError && [401,403].includes(cause.status)) setStatus(undefined);
        setError(errorMessage(cause));
        if (check && cause instanceof APIError && cause.status === 409) timer=setTimeout(() => void read("check"),5000);
      } finally {
        if (!controller.signal.aborted) setBusy(false);
      }
    }
    void read(intent);
    return () => { clearTimeout(timer); controller.abort(); window.removeEventListener(authExpiredEvent,expire); };
  },[provider,weixin,open,intent,revision]);
  function perform(action: typeof intent) { setIntent(action); reload(x=>x+1); }
  return <Panel><PanelBody className="space-y-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h3 className="font-medium">{weixin ? "微信扫码登录" : "GitHub Copilot 授权"}</h3>
      <Button type="button" variant="outline" onClick={() => {setStatus(undefined);setError("");setIntent("status");setOpen(!open);}}>{open ? "收起" : "查看登录状态"}</Button>
    </div>
    {open && <>
      {status && <p role="status">{labels[status.state] || status.state}</p>}
      {weixin && status?.state === "inactive" && <p className="text-sm">在微信通道中保存“启用”，然后到“服务”重启实例，即可在这里扫码。</p>}
      {weixin && status?.qr_image?.startsWith("data:image/png;base64,") && <img width={240} height={240} src={status.qr_image} alt="用微信扫描此二维码，完成通道登录" />}
      {!weixin && status?.user_code && <p><a href="https://github.com/login/device" target="_blank" rel="noopener noreferrer" className="underline">打开 GitHub 设备授权页</a>，输入 <strong className="select-all font-mono">{status.user_code}</strong>。</p>}
      {!weixin && status && status.state === "inactive" && <Button disabled={busy} onClick={() => perform("start")}>开始设备授权</Button>}
      {!weixin && status && status.state !== "inactive" && <Button disabled={busy} variant="outline" onClick={() => { if (window.confirm("取消待完成的 Copilot 授权并解除此实例已绑定的账号？")) perform("logout"); }}>解除授权</Button>}
      {error && <p role="alert">{error} <button className="underline" onClick={() => perform("status")}>刷新状态</button></p>}
    </>}
  </PanelBody></Panel>;
}

export function ServiceControls() {
  const [busy,setBusy] = useState(false);
  const [message,setMessage] = useState("");
  async function apply(restart:boolean) {
    const label = restart ? "重启" : "关闭";
    if (!window.confirm(`确认${label}当前实例？正在执行的任务将中断。`)) return;
    setBusy(true);setMessage("");
    try {
      await request(`/api/fkteams/${restart ? "restart" : "shutdown"}`,{method:"POST"});
      setMessage(restart ? "已请求重启。服务启动后请刷新页面；修改过监听地址或端口时请打开新地址。" : "已请求关闭。再次启动请使用部署环境的进程管理器。");
    } catch(cause) { setMessage(errorMessage(cause)); }
    finally { setBusy(false); }
  }
  return <Panel><PanelBody className="space-y-3"><h3 className="font-medium">服务运行</h3>
    <p className="text-sm text-muted-foreground">监听地址、端口、可信代理和通道连接配置在重启后生效。</p>
    <div className="flex gap-2"><Button variant="outline" disabled={busy} onClick={() => void apply(true)}>重启服务</Button>
      <Button variant="outline" disabled={busy} onClick={() => void apply(false)}>关闭服务</Button></div>
    {message && <p role="status">{message}</p>}
  </PanelBody></Panel>;
}
