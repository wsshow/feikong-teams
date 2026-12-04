import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import {
  Bot,
  Columns2,
  Maximize2,
  Minimize2,
  Monitor,
  PanelRightOpen,
  Pencil,
  Plus,
  Server,
  Terminal,
  X,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { APIError, del, get, post, put } from "@/api/client";
import { errorMessage } from "@/lib/errors";
import { ShellViewport } from "./ShellViewport";
import { TerminalHistory, type HistoryWorkspace } from "./TerminalHistory";
import "./terminal-desk.css";
import { TerminalAssistant } from "./TerminalAssistant";
import { terminalPath, type TerminalInfo } from "./terminal-api";

function TerminalPane({
  info,
  focused,
  fullscreen,
  onExpand,
  navigation,
  onInfo,
  onPending,
  onClose,
  spaces,
}: {
  info: TerminalInfo;
  focused: boolean;
  fullscreen: boolean;
  onExpand: () => void;
  navigation?: ReactNode;
  onInfo: (info: TerminalInfo) => void;
  onPending: (waiting: boolean) => void;
  onClose: () => void;
  spaces: HistoryWorkspace[];
}) {
  const assistant = Boolean(info.control || info.task);
  const [collapsed, setCollapsed] = useState(false);
  const hasAssistant = assistant || Boolean(info.ended && info.last_task);
  const reopen = useRef<HTMLButtonElement>(null);
  const readScreen = useRef<() => string>(() => "");
  const pane = useRef<HTMLElement>(null);
  const [renaming, setRenaming] = useState(false);
  const [changing, setChanging] = useState(false);
  const [confirmClose, setConfirmClose] = useState(false);
  const [error, setError] = useState("");
  const [closing, setClosing] = useState(false);
  const focusInput =
    !confirmClose &&
    !renaming &&
    (fullscreen || focused || Boolean(pane.current?.contains(document.activeElement)));
  async function switchControl() {
    setChanging(true);
    setCollapsed(false);
    setError("");
    try {
      onInfo(
        await put<TerminalInfo>(terminalPath(info.host, info.id) + "/control", {
          assistant: !assistant,
          control: info.control || "",
        }),
      );
    } catch (cause) {
      setError(errorMessage(cause));
    } finally {
      setChanging(false);
    }
  }
  const afterClose = useRef(onClose);
  afterClose.current = onClose;
  async function end() {
    setClosing(true);
    try {
      await del(terminalPath(info.host, info.id));
      afterClose.current();
    } catch (cause) {
      if (cause instanceof APIError && [403, 404, 428].includes(cause.status)) afterClose.current();
      else setError(errorMessage(cause));
    } finally {
      setClosing(false);
    }
  }
  return (
    <section
      ref={pane}
      aria-label={info.user + "@" + info.host + " · " + info.name}
      data-terminal-id={info.id}
      className="flex h-full min-h-0 min-w-0 flex-col"
    >
      <header className="terminal-pane-bar">
        {navigation ?? (
          <span className="flex min-w-0 items-center gap-2 truncate font-mono text-xs">
            <Monitor size={14} />
            {info.user}@{info.host} · {info.name}
          </span>
        )}
        <div className="terminal-actions">
          <span className="mr-1 text-xs text-muted-foreground">
            {info.ended
              ? "已结束"
              : info.proposal
                ? "待确认"
                : info.task
                  ? "助手执行中"
                  : assistant
                    ? "等待指令"
                    : "你在操作"}
          </span>
          <Button
            size="sm"
            variant="outline"
            disabled={changing || info.ended}
            onClick={() => void switchControl()}
          >
            <Bot className="size-4" />
            {assistant ? "收回控制" : "交给助手"}
          </Button>
          {hasAssistant && collapsed && (
            <Button size="sm" variant="outline" onClick={() => setCollapsed(false)} ref={reopen}>
              <PanelRightOpen className="size-4" />
              助手对话
            </Button>
          )}
          <TerminalHistory host={info.host} spaces={spaces} />
          <Button
            size="sm"
            variant="ghost"
            title={fullscreen ? "退出网页全屏" : "网页全屏"}
            aria-label={fullscreen ? "退出网页全屏" : "网页全屏"}
            onClick={onExpand}
          >
            {fullscreen ? <Minimize2 className="size-4" /> : <Maximize2 className="size-4" />}
          </Button>
          <Button
            size="sm"
            variant="ghost"
            title="重命名终端"
            aria-label="重命名终端"
            onClick={() => setRenaming(true)}
          >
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
      {renaming && (
        <form
          className="flex flex-wrap items-center gap-2 px-3 pb-2"
          onSubmit={async (event) => {
            event.preventDefault();
            const name = String(new FormData(event.currentTarget).get("name") || "").trim();
            try {
              onInfo(await put<TerminalInfo>(terminalPath(info.host, info.id), { name }));
              setRenaming(false);
            } catch (cause) {
              setError(errorMessage(cause));
            }
          }}
        >
          <input
            name="name"
            aria-label="终端名称"
            autoFocus
            maxLength={32}
            required
            defaultValue={info.name}
            placeholder="例如，应用日志"
            className="rounded-md border bg-background p-2 text-sm"
          />
          <Button size="sm">保存名称</Button>
          <Button size="sm" type="button" variant="ghost" onClick={() => setRenaming(false)}>
            取消
          </Button>
        </form>
      )}
      <div className={"terminal-body" + (fullscreen ? " terminal-body-full" : "")}>
        <ShellViewport
          info={info}
          focused={focusInput && !assistant}
          onInfo={onInfo}
          readScreen={readScreen}
        />
        {hasAssistant && (
          <TerminalAssistant
            info={info}
            readScreen={readScreen}
            focused={focusInput && !collapsed}
            onPending={onPending}
            collapsed={collapsed}
            onCollapse={() => {
              setCollapsed(true);
              requestAnimationFrame(() => reopen.current?.focus());
            }}
          />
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
  spaces,
  visible,
  connect,
}: {
  hosts: string[];
  preferred: string;
  spaces: HistoryWorkspace[];
  visible: boolean;
  connect: () => void;
}) {
  const [sessions, setSessions] = useState<TerminalInfo[]>([]);
  const [active, setActive] = useState("");
  const [split, setSplit] = useState("");
  const [showSplit, setShowSplit] = useState(false);
  const [fullId, setFullId] = useState("");
  const desk = useRef<HTMLDialogElement>(null);
  const lastShell = useRef(new Map<string, string>());
  const selectionVersion = useRef(0);
  const [waiting, setWaiting] = useState<Record<string, boolean>>({});
  const [ready, setReady] = useState(false);
  const [error, setError] = useState("");
  const [openingHost, setOpeningHost] = useState("");
  const [load, setLoad] = useState(0);
  const initial = useRef(true);
  const opening = useRef(false);
  const selected = fullId || active;
  const current = sessions.find((item) => item.id === selected);
  const host = current?.host || (hosts.includes(preferred) ? preferred : hosts[0]);
  const serverTabs = [...new Set([...hosts, ...sessions.map((item) => item.host)])];
  const splitVisible = Boolean(split && !fullId);
  useEffect(() => {
    if (host && selected) lastShell.current.set(host, selected);
    if (!visible) return;
    for (const row of desk.current?.querySelectorAll<HTMLElement>("[data-terminal-tabs]") ?? []) {
      if (!row.clientWidth) continue;
      const tab = row.querySelector<HTMLElement>('[aria-pressed="true"]');
      if (!tab) continue;
      const bounds = row.getBoundingClientRect(),
        selected = tab.getBoundingClientRect();
      if (selected.left < bounds.left) row.scrollLeft += selected.left - bounds.left;
      else if (selected.right > bounds.right) row.scrollLeft += selected.right - bounds.right;
    }
  }, [selected, visible, splitVisible, host]);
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
  const create = useCallback(async (targetHost: string, inFullscreen: boolean) => {
    if (opening.current || !targetHost) return;
    opening.current = true;
    const version = ++selectionVersion.current;
    setOpeningHost(targetHost);
    setShowSplit(false);
    setError("");
    try {
      const info = await post<TerminalInfo>(terminalPath(targetHost));
      setSessions((items) => [...items, info]);
      if (selectionVersion.current === version) {
        if (inFullscreen) setFullId(info.id);
        else setActive(info.id);
      } else {
        setActive((id) => id || info.id);
      }
    } catch (cause) {
      setError(errorMessage(cause));
    } finally {
      opening.current = false;
      setOpeningHost("");
    }
  }, []);
  useEffect(() => {
    if (initial.current && visible && ready && host) {
      initial.current = false;
      void create(host, false);
    }
  }, [ready, visible, host, create]);
  function select(item: TerminalInfo) {
    selectionVersion.current++;
    if (fullId) setFullId(item.id);
    else {
      if (item.id === split) setSplit(active);
      setActive(item.id);
    }
    setShowSplit(false);
  }
  function selectHost(target: string) {
    const items = sessions.filter((item) => item.host === target);
    const previous = items.find((item) => item.id === lastShell.current.get(target));
    const next = previous ?? items.find((item) => !item.ended) ?? items[0];
    if (next) select(next);
    else void create(target, Boolean(fullId));
  }
  function expand(id: string) {
    const dialog = desk.current;
    if (!dialog) return;
    selectionVersion.current++;
    setShowSplit(false);
    dialog.close();
    if (id) dialog.showModal();
    else dialog.setAttribute("open", "");
    setFullId(id);
  }
  function connectServer() {
    if (fullId) expand("");
    connect();
  }
  function remove(item: TerminalInfo) {
    const remaining = sessions.filter((other) => other.id !== item.id);
    const sibling = remaining.find((other) => other.host === item.host);
    const next = sibling?.id || remaining[0]?.id || "";
    setSessions((items) => items.filter((other) => other.id !== item.id));
    if (fullId === item.id) {
      if (next) setFullId(next);
      else expand("");
    }
    if (active === item.id) {
      setActive(split || next);
      setSplit("");
    } else if (split === item.id) setSplit("");
  }
  const shellTabs = (
    <div className="terminal-shell-nav">
      <div role="group" aria-label="终端会话" className="terminal-tabs" data-terminal-tabs>
        {sessions
          .filter((item) => item.host === host)
          .map((item) => (
            <button
              key={item.id}
              aria-pressed={item.id === selected}
              title={item.user + "@" + item.host + " · " + item.name}
              onClick={() => select(item)}
            >
              <Terminal size={14} />
              {item.name}
              {item.proposal || waiting[item.id]
                ? " · 待确认"
                : item.task
                  ? " · 助手执行中"
                  : item.ended
                    ? " · 已结束"
                    : ""}
            </button>
          ))}
      </div>
      <button
        className="terminal-nav-icon"
        disabled={Boolean(openingHost) || !ready || !hosts.includes(host)}
        aria-label="新建终端"
        title={host ? "在 " + host + " 新建终端" : "新建终端"}
        onClick={() => void create(host, Boolean(fullId))}
      >
        <Plus size={16} />
      </button>
    </div>
  );
  return (
    <div hidden={!visible}>
      <dialog
        ref={desk}
        open
        role={fullId ? "dialog" : "region"}
        aria-label="终端工作区"
        className={"terminal-desk" + (fullId ? " terminal-desk-full" : "")}
        onCancel={(event) => {
          if (event.target === event.currentTarget && fullId) {
            event.preventDefault();
            expand("");
          }
        }}
      >
        <div className="terminal-servers">
          <div className="terminal-tabs" role="group" aria-label="服务器" data-terminal-tabs>
            {serverTabs.map((target) => (
              <button
                key={target}
                aria-pressed={target === host}
                disabled={!ready || (Boolean(openingHost) && !sessions.some((item) => item.host === target))}
                onClick={() => selectHost(target)}
              >
                <Server size={14} />
                {target}
                {target !== host &&
                  sessions.some((item) => item.host === target && (item.proposal || waiting[item.id])) && (
                    <span className="terminal-pending">待确认</span>
                  )}
              </button>
            ))}
          </div>
          <button
            className="terminal-nav-icon"
            onClick={connectServer}
            title="连接其他服务器"
            aria-label="连接其他服务器"
          >
            <Plus size={16} />
          </button>
          {sessions.length > 1 && !fullId && (
            <button
              className="terminal-split"
              aria-expanded={splitVisible || showSplit}
              onClick={() => (split ? setSplit("") : setShowSplit(!showSplit))}
            >
              <Columns2 size={14} />
              {split ? "取消分屏" : "分屏"}
            </button>
          )}
        </div>
        {showSplit && (
          <div
            className="flex flex-wrap items-center gap-2 border-b bg-muted p-2"
            role="group"
            aria-label="选择并排终端"
          >
            {sessions
              .filter((item) => item.id !== active)
              .map((item) => (
                <Button
                  size="sm"
                  key={item.id}
                  variant="outline"
                  onClick={() => {
                    setSplit(item.id);
                    setShowSplit(false);
                  }}
                >
                  {item.host} · {item.name}
                </Button>
              ))}
          </div>
        )}
        {error && (
          <div role="alert" className="flex items-center gap-2 p-2 text-sm text-destructive">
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
        {(splitVisible || !current) && (
          <div className="terminal-pane-bar">
            {shellTabs}
            {!current && (spaces.length > 0 || host) && <TerminalHistory host={host} spaces={spaces} />}
          </div>
        )}
        {openingHost && (
          <div className="px-3 py-1 text-xs" role="status">
            正在打开 {openingHost} 的终端…
          </div>
        )}
        {!current && !openingHost && (
          <div className="py-10 text-center text-sm text-muted-foreground">
            {!ready ? (
              "正在加载终端…"
            ) : host ? (
              "点击终端栏的＋打开 Shell。"
            ) : (
              <Button variant="outline" onClick={connectServer}>
                连接服务器以打开终端
              </Button>
            )}
          </div>
        )}
        <div className={"min-h-0 flex-1 " + (splitVisible ? "grid gap-px xl:grid-cols-2" : "")}>
          {sessions.map((item) => (
            <div
              key={item.id}
              hidden={item.id !== selected && !(splitVisible && item.id === split)}
              className={"h-full min-h-0 min-w-0 bg-card " + (item.id === selected ? "order-first" : "")}
            >
              <TerminalPane
                info={item}
                focused={visible && item.id === selected}
                fullscreen={item.id === fullId}
                onExpand={() => expand(fullId ? "" : item.id)}
                navigation={!splitVisible && item.id === selected ? shellTabs : undefined}
                onInfo={update}
                onPending={(value) =>
                  setWaiting((prev) => (prev[item.id] === value ? prev : { ...prev, [item.id]: value }))
                }
                onClose={() => remove(item)}
                spaces={spaces}
              />
            </div>
          ))}
        </div>
      </dialog>
    </div>
  );
}
