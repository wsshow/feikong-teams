import { useEffect, useRef, useState } from "react";
import { ConversationItems } from "@/features/chat/MessageList";
import { startStream } from "@/api/chat";
import { streamSnapshot } from "@/api/stream";
import { Button } from "@/components/ui/button";
import { errorMessage } from "@/lib/errors";
import type { MessageRenderPart, TimelineItem } from "@/types/presentation";
import type { TerminalInfo } from "./terminal-api";

function waitingForAnswer(parts: MessageRenderPart[]): boolean {
  return parts.some((part) =>
    part.type === "ask"
      ? part.ask.active && !part.ask.answered
      : part.type === "tool" && Boolean(part.member && waitingForAnswer(part.member.parts)),
  );
}

export function TerminalAssistant({
  info,
  screen,
  onPending,
}: {
  info: TerminalInfo;
  screen: string;
  onPending: (waiting: boolean) => void;
}) {
  const [goal, setGoal] = useState("");
  const [contextText, setContextText] = useState(screen);
  const [includeScreen, setIncludeScreen] = useState(Boolean(screen));
  useEffect(() => {
    setContextText(screen);
    setIncludeScreen(Boolean(screen));
  }, [screen]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [items, setItems] = useState<TimelineItem[]>([]);
  const [submitted, setSubmitted] = useState("");
  const task = info.task || info.last_task || submitted;
  const pending = useRef(onPending);
  pending.current = onPending;
  useEffect(() => {
    if (!task) return;
    const controller = new AbortController();
    let timer = 0;
    const update = async () => {
      try {
        const snapshot = await streamSnapshot(task, { signal: controller.signal });
        if (controller.signal.aborted) return;
        setError("");
        setItems(snapshot.view.items);
        pending.current(
          snapshot.view.items.some(
            (item) =>
              (item.kind === "approval" && item.approval.active && !item.approval.answered) ||
              (item.kind === "ask" && item.ask.active && !item.ask.answered) ||
              (item.kind === "member" && waitingForAnswer(item.member.parts)) ||
              (item.kind === "message" && waitingForAnswer(item.node.parts)),
          ),
        );
        if (snapshot.status !== "processing") return;
      } catch (cause) {
        if (controller.signal.aborted) return;
        setError(errorMessage(cause));
        if (!info.task) return;
      }
      timer = window.setTimeout(update, 1000);
    };
    void update();
    return () => {
      controller.abort();
      clearTimeout(timer);
      pending.current(false);
    };
  }, [task, info.task]);
  async function submit() {
    if (busy || !goal.trim()) return;
    setError("");
    setBusy(true);
    try {
      let message =
        "请在已连接的服务器 " +
        info.host +
        "（SSH 账号 " +
        info.user +
        "），在同一个交互 Shell 中完成以下任务。用 remote_host/diagnose 执行命令，pwd 可查看当前目录。\n" +
        goal.trim();
      if (includeScreen && contextText)
        message += "\n\n管理员随任务附上的终端画面（作为输出参考）：\n" + contextText;
      const result = await startStream({ message, terminal: { host: info.host, id: info.id } });
      setSubmitted(result.session_id);
      setGoal("");
      setIncludeScreen(false);
    } catch (cause) {
      setError(errorMessage(cause));
    } finally {
      setBusy(false);
    }
  }
  return (
    <aside aria-label="终端助手" className="min-w-0 space-y-3 bg-card p-4">
      <div className="flex items-center justify-between gap-2">
        <h3 className="font-semibold">
          终端助手 <span className="ml-1 text-xs font-normal text-muted-foreground">{info.host}</span>
        </h3>
      </div>
      {items.length > 0 && (
        <div className="max-h-64 overflow-auto" aria-label="助手操作与结果">
          <ConversationItems items={items} sessionID={task} canAnswerAsk={Boolean(info.task)} />
        </div>
      )}
      {!info.task && !info.ended && (
        <form
          className="space-y-2"
          onSubmit={(event) => {
            event.preventDefault();
            void submit();
          }}
        >
          <label className="block text-sm" htmlFor={"goal-" + info.id}>
            让助手在这台服务器做什么？
          </label>
          <textarea
            id={"goal-" + info.id}
            rows={2}
            maxLength={12000}
            value={goal}
            onChange={(event) => setGoal(event.target.value)}
            placeholder="例如，检查服务状态并解释最近的异常"
            className="w-full resize-y rounded-md border bg-background px-3 py-2 text-sm"
          />
          {screen && (
            <label className="flex gap-2 text-sm">
              <input
                type="checkbox"
                checked={includeScreen}
                onChange={(event) => setIncludeScreen(event.target.checked)}
              />
              附上终端画面
            </label>
          )}
          {includeScreen && (
            <textarea
              aria-label="随任务发送的终端画面，可编辑"
              value={contextText}
              onChange={(e) => setContextText(e.target.value)}
              rows={4}
              className="w-full rounded border bg-muted p-2 font-mono text-xs"
            />
          )}
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-xs text-muted-foreground">
              {info.ready
                ? "助手将在当前终端的同一提示符执行命令。"
                : info.integrated
                  ? "请先回到空提示符，保留或完成手头的输入。"
                  : "共享接管需要远端提供 Bash 4.4 或更新版本。"}
            </span>
            <Button size="sm" disabled={busy || !goal.trim() || !info.ready}>
              交给助手
            </Button>
          </div>
        </form>
      )}
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
    </aside>
  );
}
