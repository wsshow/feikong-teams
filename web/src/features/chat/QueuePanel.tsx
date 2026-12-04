import { ArrowDown, ArrowUp, CornerDownRight, MessageSquare, MoreHorizontal, Pencil, Route, Trash2 } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useStore } from "react-redux";
import { useAppDispatch, useAppSelector } from "@/app/hooks";
import { chatActions, type RootState } from "@/app/store";
import { changeQueueKind, deleteQueueItem, moveQueueItem, streamQueue } from "@/api/stream";
import { Button } from "@/components/ui/button";
import { errorMessage } from "@/lib/errors";
import type { QueueItem } from "@/types/events";
import { actionSummary, decodeUIAction } from "./openui/protocol";

export function QueuePanel({ onEditMessage }: { onEditMessage: (message: string) => void }) {
  const dispatch = useAppDispatch();
  const sessionID = useAppSelector((state) => state.chat.activeSessionID);
  const store = useStore<RootState>();
  const running = useAppSelector((state) => state.chat.runningTasks[sessionID]?.phase === "processing");
  const queue = useAppSelector((state) => state.chat.queue);
  const [openMenuID, setOpenMenuID] = useState("");
  const panelRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (!openMenuID) return;
    const closeOnOutsidePointer = (event: PointerEvent) => {
      const panel = panelRef.current;
      if (panel?.contains(event.target as Node)) return;
      setOpenMenuID("");
    };

    document.addEventListener("pointerdown", closeOnOutsidePointer);
    return () => document.removeEventListener("pointerdown", closeOnOutsidePointer);
  }, [openMenuID]);

  if (!queue.length) return null;

  async function refresh(action: () => Promise<{ queue: QueueItem[] }>, onSuccess?: () => void) {
    const before = store.getState().chat.queue;
    setOpenMenuID("");
    try {
      const result = await action();
      const chat = store.getState().chat;
      if (chat.activeSessionID !== sessionID) return false;
      // 消费事件可能早于 HTTP 响应到达，此时保留流中较新的队列。
      if (chat.queue === before) {
        dispatch(chatActions.setQueue(result.queue));
      } else if (!chat.runningTasks[sessionID]) {
        // 空闲会话没有事件订阅，并发修改后重新读取已保存的队列。
        const latest = await streamQueue(sessionID);
        const current = store.getState().chat;
        if (current.activeSessionID === sessionID && current.queue === chat.queue) dispatch(chatActions.setQueue(latest.queue));
      }
      if (store.getState().chat.activeSessionID !== sessionID) return false;
      onSuccess?.();
      return true;
    } catch (cause) {
      if (store.getState().chat.activeSessionID === sessionID) dispatch(chatActions.setError(errorMessage(cause)));
      return false;
    }
  }

  return (
    <div ref={panelRef} className="relative z-0 mx-auto -mb-5 max-h-36 w-[calc(100%-2rem)] overflow-visible rounded-t-[1.35rem] border border-b-0 border-border/55 bg-card/80 px-4 pb-7 pt-3 shadow-surface backdrop-blur sm:w-[calc(100%-4rem)] sm:px-5">
      <div className="space-y-1">
        {queue.map((item) => (
          <QueueRow
            key={`${sessionID}:${item.queue_id}:${running}`}
            running={running}
            item={item}
            sessionID={sessionID}
            menuOpen={openMenuID === item.queue_id}
            onToggleMenu={() => setOpenMenuID(openMenuID === item.queue_id ? "" : item.queue_id)}
            onEditMessage={onEditMessage}
            onRefresh={refresh}
          />
        ))}
      </div>
    </div>
  );
}

function QueueRow({
  item,
  running,
  sessionID,
  menuOpen,
  onToggleMenu,
  onEditMessage,
  onRefresh,
}: {
  item: QueueItem;
  running: boolean;
  sessionID: string;
  menuOpen: boolean;
  onToggleMenu: () => void;
  onEditMessage: (message: string) => void;
  onRefresh: (action: () => Promise<{ queue: QueueItem[] }>, onSuccess?: () => void) => Promise<boolean>;
}) {
  const [steerRequested, setSteerRequested] = useState(false);
  const isSteering = item.kind === "steering";
  const text = queueItemText(item);
  const action = decodeUIAction(text);
  const displayText = action ? actionSummary(action) : text;

  const waiting = steerRequested || (running && isSteering);

  async function steer() {
    setSteerRequested(true);
    const accepted = await onRefresh(() => changeQueueKind(sessionID, item.queue_id, "steering"));
    if (!accepted || !running) setSteerRequested(false);
  }

  return (
    <div className="relative flex min-h-8 items-center gap-2 rounded-md px-1 sm:px-2">
      <MessageSquare className="h-3.5 w-3.5 shrink-0 text-muted-foreground/55" />
      <div
        className="min-w-0 flex-1 truncate text-sm font-semibold leading-7 text-foreground/76"
        title={displayText}
      >
        {displayText || "空消息"}
      </div>
      {waiting ? (
        <span role="status" className="flex shrink-0 items-center gap-1.5 px-2 text-sm text-muted-foreground">
          <Route aria-hidden="true" className="h-3.5 w-3.5" />
          等待执行
        </span>
      ) : (
        <div className="flex shrink-0 items-center gap-1">
          <Button
            className="h-7 px-2 text-sm font-semibold text-muted-foreground hover:bg-accent/65 hover:text-foreground"
            size="sm"
            variant="ghost"
            disabled={isSteering}
            onClick={() => void steer()}
            title="在下一次模型调用前发送"
          >
            <Route className="h-3.5 w-3.5" />
            转向
          </Button>
          <Button
            className="h-7 w-7 text-muted-foreground hover:bg-destructive/10 hover:text-destructive"
            size="icon"
            variant="ghost"
            onClick={() => onRefresh(() => deleteQueueItem(sessionID, item.queue_id))}
            aria-label="删除"
          >
            <Trash2 className="h-3.5 w-3.5" />
          </Button>
          <Button
            className="h-7 w-7 text-muted-foreground hover:bg-accent/65 hover:text-foreground"
            size="icon"
            variant="ghost"
            onClick={onToggleMenu}
            aria-label="更多"
            aria-expanded={menuOpen}
          >
            <MoreHorizontal className="h-3.5 w-3.5" />
          </Button>
        </div>
      )}
      {menuOpen && !waiting ? (
        <div className="absolute bottom-[calc(100%+0.25rem)] right-2 z-50 w-32 overflow-hidden rounded-md border border-border bg-card py-1 text-sm shadow-popover">
          <button className="flex w-full items-center gap-2 px-3 py-2 text-left hover:bg-muted" type="button" onClick={() => void onRefresh(() => deleteQueueItem(sessionID, item.queue_id), () => onEditMessage(displayText))}>
            <Pencil className="h-3.5 w-3.5" />
            编辑
          </button>
          <button className="flex w-full items-center gap-2 px-3 py-2 text-left hover:bg-muted" type="button" onClick={() => onRefresh(() => moveQueueItem(sessionID, item.queue_id, "up"))}>
            <ArrowUp className="h-3.5 w-3.5" />
            上移
          </button>
          <button className="flex w-full items-center gap-2 px-3 py-2 text-left hover:bg-muted" type="button" onClick={() => onRefresh(() => moveQueueItem(sessionID, item.queue_id, "down"))}>
            <ArrowDown className="h-3.5 w-3.5" />
            下移
          </button>
          <button className="flex w-full items-center gap-2 px-3 py-2 text-left hover:bg-muted" type="button" onClick={() => onRefresh(() => changeQueueKind(sessionID, item.queue_id, "follow_up"))}>
            <CornerDownRight className="h-3.5 w-3.5" />
            后续
          </button>
        </div>
      ) : null}
    </div>
  );
}

function queueItemText(item: { display_text?: string; text?: string; content?: string; message?: string }) {
  return item.display_text || item.text || item.content || item.message || "";
}
