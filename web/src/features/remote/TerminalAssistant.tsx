import { useEffect, useRef, useState } from "react";
import { ConversationItems } from "@/features/chat/MessageList";
import { startStream } from "@/api/chat";
import { streamSnapshot } from "@/api/stream";
import { ArrowUp, Bot, PanelRightClose, Terminal } from "lucide-react";
import { errorMessage } from "@/lib/errors";
import type { MessageRenderPart, TimelineItem } from "@/types/presentation";
import { post } from "@/api/client";
import { terminalPath, type TerminalInfo } from "./terminal-api";

function waitingForAnswer(parts: MessageRenderPart[]): boolean {
  return parts.some((part) =>
    part.type === "ask"
      ? part.ask.active && !part.ask.answered
      : part.type === "tool" && Boolean(part.member && waitingForAnswer(part.member.parts)),
  );
}

export function TerminalAssistant({
  info,
  readScreen,
  focused,
  collapsed,
  onCollapse,
  onPending,
}: {
  info: TerminalInfo;
  readScreen: { current: () => string };
  focused: boolean;
  collapsed: boolean;
  onCollapse: () => void;
  onPending: (waiting: boolean) => void;
}) {
  const [goal, setGoal] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<{ task: string; items: TimelineItem[] }>();
  const [submitted, setSubmitted] = useState("");
  const task = info.task || info.last_task || "";
  const sending = useRef(false);
  const input = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    if (submitted === info.last_task) setSubmitted("");
  }, [info.last_task, submitted]);
  useEffect(() => {
    const field = input.current;
    if (field && (focused || field.closest("[data-terminal-id]")?.contains(document.activeElement))) {
      field.focus({ preventScroll: true });
    }
  }, [focused, info.task, info.control]);
  const viewport = useRef<HTMLDivElement>(null);
  const following = useRef(true);
  const [deciding, setDeciding] = useState("");
  const [reviewError, setReviewError] = useState("");
  const proposal = info.proposal;
  useEffect(() => {
    setReviewError("");
  }, [proposal?.id]);
  async function decide(execute: boolean) {
    if (!proposal || deciding) return;
    setDeciding(proposal.id);
    setReviewError("");
    try {
      await post(terminalPath(info.host, info.id) + "/proposals/" + encodeURIComponent(proposal.id), {
        execute,
      });
    } catch (cause) {
      setReviewError(errorMessage(cause));
    } finally {
      setDeciding("");
    }
  }
  useEffect(() => {
    const el = viewport.current;
    if (el && following.current && !collapsed) el.scrollTop = el.scrollHeight;
  }, [result, collapsed]);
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
        setResult({
          task,
          items: snapshot.view.items.map((item) => {
            if (item.kind !== "message" || item.node.message.role !== "user") return item;
            const content = item.node.message.content;
            // 兼容旧终端把画面和管理员指令拼进同一条历史消息的格式。
            const marker = "\n\n管理员指令：\n";
            if (
              !content.startsWith("请在 ") ||
              !content.includes("的当前交互 Shell 中使用 remote_host/diagnose") ||
              !content.includes(marker)
            )
              return item;
            return {
              ...item,
              node: {
                ...item.node,
                message: {
                  ...item.node.message,
                  content: content.slice(content.lastIndexOf(marker) + marker.length),
                },
              },
            };
          }),
        });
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
    if (
      sending.current ||
      submitted ||
      !info.control ||
      info.task ||
      info.ended ||
      !info.ready ||
      !goal.trim()
    )
      return;
    sending.current = true;
    setError("");
    setBusy(true);
    try {
      const screen = readScreen.current();
      const response = await startStream({
        message: goal.trim(),
        terminal: { host: info.host, id: info.id, control: info.control, screen },
      });
      following.current = true;
      setSubmitted(response.session_id);
      setGoal("");
    } catch (cause) {
      setError(errorMessage(cause));
    } finally {
      sending.current = false;
      setBusy(false);
    }
  }
  return (
    <aside aria-label="终端助手" hidden={collapsed} className="terminal-assistant">
      <header className="flex shrink-0 items-center gap-2 border-b border-border px-4 py-3">
        <Bot className="size-5 text-primary" />
        <h3 className="flex-1 text-sm font-semibold">终端助手</h3>
        <button
          type="button"
          onClick={onCollapse}
          aria-label="收起助手对话"
          title="收起助手对话"
          className="rounded p-2 text-muted-foreground hover:bg-accent"
        >
          <PanelRightClose size={16} />
        </button>
      </header>
      <div
        ref={viewport}
        className="terminal-conversation"
        aria-label="助手操作与结果"
        onScroll={(event) => {
          const el = event.currentTarget;
          following.current = el.scrollHeight - el.scrollTop - el.clientHeight < 48;
        }}
      >
        {result?.task === task && result.items.length > 0 ? (
          <ConversationItems items={result.items} sessionID={task} canAnswerAsk={Boolean(info.task)} />
        ) : (
          <div className="terminal-chat-empty">
            <Terminal size={22} />
            <p>{info.task ? "正在处理指令…" : "想在这台服务器上做什么？"}</p>
            <span>
              {info.user}@{info.host}
            </span>
          </div>
        )}
      </div>
      {proposal && (
        <section aria-label="待执行命令" className="terminal-review">
          <div className="flex flex-wrap items-baseline justify-between gap-1">
            <strong>待执行命令</strong>
            <code>
              {info.user}@{info.host}
            </code>
          </div>
          <pre dir="ltr">{proposal.command}</pre>
          <div className="flex justify-end gap-2">
            <button type="button" disabled={Boolean(deciding)} onClick={() => void decide(false)}>
              拒绝
            </button>
            <button type="button" disabled={Boolean(deciding)} onClick={() => void decide(true)}>
              执行
            </button>
          </div>
          {reviewError && <p role="alert">{reviewError}</p>}
        </section>
      )}
      {info.control && !info.task && !info.ended && (
        <form
          className="terminal-composer"
          onSubmit={(event) => {
            event.preventDefault();
            void submit();
          }}
        >
          <label htmlFor={"goal-" + info.id} className="sr-only">
            <Bot size={16} />
            助手
          </label>
          <textarea
            ref={input}
            id={"goal-" + info.id}
            aria-label="助手指令"
            rows={1}
            maxLength={12000}
            value={goal}
            readOnly={busy || Boolean(submitted)}
            onChange={(event) => setGoal(event.target.value)}
            onKeyDown={(event) => {
              if (
                event.key !== "Enter" ||
                event.shiftKey ||
                event.nativeEvent.isComposing ||
                event.nativeEvent.keyCode === 229
              )
                return;
              event.preventDefault();
              void submit();
            }}
            placeholder="向助手发送指令…"
            className="max-h-28 min-h-8 min-w-0 flex-1 resize-none rounded bg-transparent px-1 py-1.5 text-sm text-white outline-none placeholder:text-slate-400 [field-sizing:content]"
          />
          <button
            type="submit"
            aria-label="发送指令"
            title="回车发送，Shift+回车换行"
            disabled={busy || Boolean(submitted) || !goal.trim() || !info.ready}
            className="flex size-8 shrink-0 items-center justify-center rounded-md bg-[#9de1d0] text-[#101820] disabled:opacity-40"
          >
            <ArrowUp size={16} />
          </button>
        </form>
      )}
      {error && (
        <p role="alert" className="px-3 py-2 text-sm text-red-200">
          {error}
        </p>
      )}
    </aside>
  );
}
