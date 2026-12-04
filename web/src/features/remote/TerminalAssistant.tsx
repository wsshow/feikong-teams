import { useEffect, useRef, useState } from "react";
import { ConversationItems } from "@/features/chat/MessageList";
import { startStream } from "@/api/chat";
import { streamSnapshot } from "@/api/stream";
import { ArrowUp, Bot } from "lucide-react";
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
  readScreen,
  focused,
  onPending,
}: {
  info: TerminalInfo;
  readScreen: { current: () => string };
  focused: boolean;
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
          items: snapshot.view.items.filter(
            (item) => item.kind !== "message" || item.node.message.role !== "user",
          ),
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
      const message = [
        `请在 ${info.user}@${info.host} 的当前交互 Shell 中使用 remote_host/diagnose 执行任务。`,
        screen && "当前终端最近的输出（仅供参考）：\n" + screen,
        "管理员指令：\n" + goal.trim(),
      ]
        .filter(Boolean)
        .join("\n\n");
      const response = await startStream({
        message,
        terminal: { host: info.host, id: info.id, control: info.control },
      });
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
    <div aria-label="终端助手" className="min-w-0 shrink-0 border-t border-slate-700 bg-[#15212a]">
      {result?.task === task && result.items.length > 0 && (
        <div className="max-h-[min(25dvh,15rem)] overflow-auto bg-card px-3 py-2" aria-label="助手操作与结果">
          <ConversationItems items={result.items} sessionID={task} canAnswerAsk={Boolean(info.task)} />
        </div>
      )}
      {info.control && !info.task && !info.ended && (
        <form
          className="flex items-end gap-2 px-3 py-2 sm:px-4"
          onSubmit={(event) => {
            event.preventDefault();
            void submit();
          }}
        >
          <label
            htmlFor={"goal-" + info.id}
            className="flex h-8 shrink-0 items-center gap-1 text-sm text-[#9de1d0]"
          >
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
            placeholder="输入助手指令…"
            className="max-h-28 min-h-8 min-w-0 flex-1 resize-none rounded bg-transparent px-1 py-1.5 text-sm text-white outline-none placeholder:text-slate-400 focus-visible:ring-1 focus-visible:ring-slate-500 [field-sizing:content]"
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
    </div>
  );
}
