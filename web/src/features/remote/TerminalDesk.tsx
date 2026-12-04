import { useCallback, useEffect, useRef, useState } from "react";
import { Bot, ChevronDown, Columns2, Monitor, Pencil, Plus, Terminal, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { APIError, del, get, post, put } from "@/api/client";
import { stopStream } from "@/api/chat";
import { errorMessage } from "@/lib/errors";
import { ShellViewport } from "./ShellViewport";
import { RemoteTerminal } from "./RemoteTerminal";
import { TerminalAssistant } from "./TerminalAssistant";
import { terminalPath, type TerminalInfo } from "./terminal-api";

function TerminalPane({
  info,
  focused,
  onInfo,
  onPending,
  onClose,
  onRename,
}: {
  info: TerminalInfo;
  focused: boolean;
  onInfo: (info: TerminalInfo) => void;
  onPending: (waiting: boolean) => void;
  onClose: () => void;
  onRename: () => void;
}) {
  const [assistant, setAssistant] = useState(Boolean(info.task));
  const readScreen = useRef<() => string>(() => "");
  const [contextText, setContextText] = useState("");
  const [reclaiming, setReclaiming] = useState(false);
  const [confirmClose, setConfirmClose] = useState(false);
  const [error, setError] = useState("");
  const [closing, setClosing] = useState(false);
  async function end() {
    setClosing(true);
    try {
      await del(terminalPath(info.host, info.id));
      onClose();
    } catch (cause) {
      if (cause instanceof APIError && [403, 404, 428].includes(cause.status)) onClose();
      else setError(errorMessage(cause));
    } finally {
      setClosing(false);
    }
  }
  return (
    <section data-terminal-id={info.id} className="min-w-0 overflow-hidden rounded-lg border bg-card">
      <header className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
        <div className="flex min-w-0 items-center gap-2">
          <Monitor className="size-4 shrink-0 text-muted-foreground" />
          <span className="break-all font-mono text-sm">
            {info.user}@{info.host}
          </span>
        </div>
        <div className="flex items-center gap-1">
          <span className="mr-1 text-xs text-muted-foreground">
            {info.ended ? "已结束" : info.task ? "助手操作中" : "你在操作"}
          </span>
          <Button
            size="sm"
            variant="outline"
            disabled={reclaiming || (info.ended && !info.last_task)}
            onClick={async () => {
              if (info.task) {
                setReclaiming(true);
                setError("");
                try {
                  await stopStream(info.task);
                  setAssistant(false);
                } catch (cause) {
                  setError(errorMessage(cause));
                } finally {
                  setReclaiming(false);
                }
              } else {
                setContextText(readScreen.current());
                setAssistant((value) => !value);
              }
            }}
          >
            <Bot className="size-4" />
            {info.task ? "收回控制" : assistant ? "收起助手" : info.ended ? "查看记录" : "交给助手"}
          </Button>
          <Button size="sm" variant="ghost" title="重命名终端" aria-label="重命名终端" onClick={onRename}>
            <Pencil className="size-3.5" />
          </Button>
          <Button
            size="sm"
            variant="ghost"
            title="结束终端"
            aria-label="结束终端"
            onClick={() => (info.ended ? void end() : setConfirmClose(true))}
          >
            <X className="size-4" />
          </Button>
        </div>
      </header>
      <div
        className={
          assistant || info.task
            ? "grid grid-cols-[repeat(auto-fit,minmax(min(100%,25rem),1fr))] gap-px bg-border"
            : ""
        }
      >
        <ShellViewport
          info={info}
          focused={focused && !confirmClose}
          onInfo={onInfo}
          readScreen={readScreen}
        />
        {(assistant || info.task) && (
          <TerminalAssistant info={info} screen={contextText} onPending={onPending} />
        )}
      </div>
      {confirmClose && (
        <div
          className="flex flex-wrap items-center gap-2 border-t px-3 py-2"
          role="group"
          aria-label="确认结束终端"
        >
          <span className="mr-auto text-sm">
            结束 {info.host} 的 Shell{info.task ? " 和助手任务" : ""}？
          </span>
          <Button size="sm" variant="ghost" onClick={() => setConfirmClose(false)}>
            返回终端
          </Button>
          <Button size="sm" variant="destructive" disabled={closing} onClick={() => void end()}>
            结束会话
          </Button>
        </div>
      )}
      {error && (
        <p role="alert" className="p-2 text-sm text-destructive">
          {error}
        </p>
      )}
    </section>
  );
}

export function TerminalDesk({
  hosts,
  preferred,
  visible,
  connect,
}: {
  hosts: string[];
  preferred: string;
  visible: boolean;
  connect: () => void;
}) {
  const [sessions, setSessions] = useState<TerminalInfo[]>([]);
  const [active, setActive] = useState("");
  const [split, setSplit] = useState("");
  const [menu, setMenu] = useState<"hosts" | "split">();
  const [history, setHistory] = useState(false);
  const [renaming, setRenaming] = useState("");
  const [waiting, setWaiting] = useState<Record<string, boolean>>({});
  const [ready, setReady] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [load, setLoad] = useState(0);
  const tabStrip = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const strip = tabStrip.current;
    const tab = strip?.querySelector<HTMLButtonElement>('[aria-pressed="true"]');
    if (!strip || !tab || !visible) return;
    const bounds = strip.getBoundingClientRect(),
      selected = tab.getBoundingClientRect();
    if (selected.left < bounds.left) strip.scrollLeft += selected.left - bounds.left;
    else if (selected.right > bounds.right) strip.scrollLeft += selected.right - bounds.right;
  }, [active, visible]);
  const initial = useRef(true);
  const opening = useRef(false);
  useEffect(() => {
    const controller = new AbortController();
    void get<TerminalInfo[]>("/api/fkteams/remote/admin/terminals", { signal: controller.signal })
      .then((items) => {
        if (controller.signal.aborted) return;
        setSessions(items);
        setActive(items[0]?.id || "");
        if (items.length) initial.current = false;
        setReady(true);
      })
      .catch((cause) => {
        if (!controller.signal.aborted) setError(errorMessage(cause));
      });
    return () => controller.abort();
  }, [load]);
  const update = useCallback((info: TerminalInfo) => {
    setSessions((items) => items.map((item) => (item.id === info.id ? info : item)));
  }, []);
  const create = useCallback(async (host: string) => {
    if (opening.current || !host) return;
    opening.current = true;
    setBusy(true);
    setMenu(undefined);
    setError("");
    try {
      const info = await post<TerminalInfo>(terminalPath(host));
      setSessions((items) => [...items, info]);
      setActive(info.id);
    } catch (cause) {
      setError(errorMessage(cause));
    } finally {
      opening.current = false;
      setBusy(false);
    }
  }, []);
  const current = sessions.find((item) => item.id === active);
  const newHost =
    current && hosts.includes(current.host) ? current.host : hosts.includes(preferred) ? preferred : hosts[0];
  useEffect(() => {
    if (initial.current && visible && ready && newHost) {
      initial.current = false;
      void create(newHost);
    }
  }, [ready, visible, newHost, create]);
  function select(id: string) {
    if (id === split) setSplit(active);
    setActive(id);
    setMenu(undefined);
  }
  function remove(id: string) {
    setSessions((items) => items.filter((item) => item.id !== id));
    if (active === id) {
      setActive(split || sessions.find((item) => item.id !== id)?.id || "");
      setSplit("");
    } else if (split === id) setSplit("");
  }
  function title(item: TerminalInfo) {
    return item.host + " · " + item.name;
  }
  return (
    <div hidden={!visible} className="space-y-3">
      <div className="relative flex flex-wrap items-center gap-2 border-b pb-2">
        <div
          ref={tabStrip}
          aria-label="终端会话"
          className="flex min-w-0 basis-full gap-1 overflow-x-auto sm:flex-1"
        >
          {sessions.map((item) => (
            <Button
              key={item.id}
              size="sm"
              variant={active === item.id ? "secondary" : "ghost"}
              aria-pressed={active === item.id}
              className="shrink-0"
              onClick={() => select(item.id)}
            >
              <Terminal className="size-3.5" />
              {title(item)}
              {waiting[item.id] ? " · 待确认" : item.task ? " · 助手执行中" : item.ended ? " · 已结束" : ""}
            </Button>
          ))}
        </div>
        <div className="flex gap-1">
          <Button
            size="sm"
            variant="outline"
            disabled={busy || !ready || !newHost}
            onClick={() => void create(newHost)}
          >
            <Plus className="size-4" />
            新建终端
          </Button>
          <Button
            size="sm"
            variant="ghost"
            aria-label="选择服务器新建终端"
            aria-expanded={menu === "hosts"}
            onClick={() => setMenu(menu === "hosts" ? undefined : "hosts")}
          >
            <ChevronDown className="size-4" />
          </Button>
          {sessions.length > 1 && (
            <Button
              size="sm"
              variant="ghost"
              aria-expanded={menu === "split"}
              onClick={() => (split ? setSplit("") : setMenu(menu === "split" ? undefined : "split"))}
            >
              <Columns2 className="size-4" />
              {split ? "取消分屏" : "分屏"}
            </Button>
          )}
        </div>
      </div>
      {menu && (
        <div
          className="flex flex-wrap items-center gap-2 rounded-md bg-muted p-2"
          aria-label={menu === "hosts" ? "选择服务器" : "选择并排终端"}
        >
          {menu === "hosts" ? (
            <>
              {hosts.map((host) => (
                <Button
                  size="sm"
                  key={host}
                  variant="outline"
                  disabled={busy}
                  onClick={() => void create(host)}
                >
                  {host}
                </Button>
              ))}
              <Button size="sm" variant="ghost" onClick={connect}>
                连接其他服务器
              </Button>
            </>
          ) : (
            sessions
              .filter((item) => item.id !== active)
              .map((item) => (
                <Button
                  size="sm"
                  key={item.id}
                  variant="outline"
                  onClick={() => {
                    setSplit(item.id);
                    setMenu(undefined);
                  }}
                >
                  {title(item)}
                </Button>
              ))
          )}
        </div>
      )}
      {renaming && (
        <form
          className="flex items-center gap-2"
          onSubmit={async (event) => {
            event.preventDefault();
            const name = String(new FormData(event.currentTarget).get("name") || "").trim();
            const item = sessions.find((entry) => entry.id === renaming);
            if (!item) return;
            try {
              update(await put<TerminalInfo>(terminalPath(item.host, item.id), { name }));
              setRenaming("");
            } catch (cause) {
              setError(errorMessage(cause));
            }
          }}
        >
          <input
            key={renaming}
            name="name"
            aria-label="终端名称"
            autoFocus
            maxLength={32}
            required
            defaultValue={sessions.find((entry) => entry.id === renaming)?.name}
            placeholder="例如，应用日志"
            className="rounded-md border bg-background p-2 text-sm"
          />
          <Button size="sm">保存名称</Button>
          <Button size="sm" type="button" variant="ghost" onClick={() => setRenaming("")}>
            取消
          </Button>
        </form>
      )}
      {error && (
        <div role="alert" className="flex items-center gap-2 text-sm text-destructive">
          {error}
          {!ready && (
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                setError("");
                setLoad((n) => n + 1);
              }}
            >
              重试
            </Button>
          )}
        </div>
      )}
      {!sessions.length && (
        <div className="py-10 text-center text-sm text-muted-foreground">
          {busy || !ready ? (
            "正在打开终端…"
          ) : newHost ? (
            "选择「新建终端」开始工作。"
          ) : (
            <Button variant="outline" onClick={connect}>
              连接服务器以打开终端
            </Button>
          )}
        </div>
      )}
      <div className={split ? "grid gap-3 xl:grid-cols-2" : ""}>
        {sessions.map((item) => (
          <div
            key={item.id}
            hidden={item.id !== active && item.id !== split}
            className={"min-w-0 " + (item.id === active ? "order-first" : "")}
          >
            <TerminalPane
              info={item}
              focused={visible && item.id === active}
              onInfo={update}
              onPending={(value) =>
                setWaiting((prev) => (prev[item.id] === value ? prev : { ...prev, [item.id]: value }))
              }
              onClose={() => remove(item.id)}
              onRename={() => setRenaming(item.id)}
            />
          </div>
        ))}
      </div>
      {current && (
        <div>
          <Button
            size="sm"
            variant="ghost"
            aria-expanded={history}
            onClick={() => setHistory((value) => !value)}
          >
            主机命令记录
          </Button>
          {history && (
            <RemoteTerminal key={current.host} workspace={{ id: "", host_id: current.host, root: "/" }} />
          )}
        </div>
      )}
    </div>
  );
}
