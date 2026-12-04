import { useEffect, useRef, useState } from "react";
import type { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { ArrowDown } from "lucide-react";
import { APIError, get } from "@/api/client";
import { errorMessage } from "@/lib/errors";
import { terminalContext } from "./terminal-context";
import { terminalPath, type TerminalInfo } from "./terminal-api";

interface Props {
  info: TerminalInfo;
  focused: boolean;
  onInfo: (info: TerminalInfo) => void;
  readScreen: { current: () => string };
}

export function ShellViewport({ info, focused, onInfo, readScreen }: Props) {
  const container = useRef<HTMLDivElement>(null);
  const terminal = useRef<Terminal | null>(null);
  const callbacks = useRef({ onInfo, readScreen, focused });
  callbacks.current = { onInfo, readScreen, focused };
  const [status, setStatus] = useState("正在连接…");
  const [scrolled, setScrolled] = useState(false);
  const path = terminalPath(info.host, info.id);

  useEffect(() => {
    const controller = new AbortController();
    const signal = controller.signal;
    let dispose: (() => void) | undefined;
    async function mount() {
      const [{ Terminal }, { FitAddon }] = await Promise.all([
        import("@xterm/xterm"),
        import("@xterm/addon-fit"),
      ]);
      if (signal.aborted || !container.current) return;
      const node = container.current;
      const term = new Terminal({
        cursorBlink: true,
        fontSize: 14,
        lineHeight: 1.22,
        scrollback: 4000,
        fontFamily: '"SFMono-Regular", Consolas, "Liberation Mono", monospace',
        theme: {
          background: "#101820",
          foreground: "#e1ebef",
          cursor: "#9de1d0",
          selectionBackground: "#35515e",
        },
        disableStdin: true,
        screenReaderMode: true,
      });
      terminal.current = term;
      const fit = new FitAddon();
      term.loadAddon(fit);
      term.open(node);
      let socket: WebSocket | undefined;
      let timer = 0;
      let retry = 0;
      let offset = 0;
      let ended = false;
      let latest = info;
      let writable = false;
      const sendSize = () => {
        if (node.clientWidth < 32 || node.clientHeight < 32) return;
        fit.fit();
        if (socket?.readyState === WebSocket.OPEN)
          socket.send(
            JSON.stringify({
              cols: Math.min(1000, Math.max(2, term.cols)),
              rows: Math.min(500, Math.max(1, term.rows)),
            }),
          );
      };
      const observer = new ResizeObserver(sendSize);
      observer.observe(node);
      const send = (bytes: Uint8Array) => {
        if (!writable || socket?.readyState !== WebSocket.OPEN) return;
        for (let i = 0; i < bytes.length; i += 32768) socket.send(bytes.subarray(i, i + 32768));
      };
      const encoder = new TextEncoder();
      term.onData((input) => send(encoder.encode(input)));
      term.onBinary((input) => send(Uint8Array.from(input, (char) => char.charCodeAt(0))));
      readScreen.current = () => {
        const buffer = term.buffer.active;
        const lines = [];
        const end = buffer.baseY + buffer.cursorY;
        for (let i = Math.max(0, end - 19); i <= end; i++)
          lines.push(buffer.getLine(i)?.translateToString(true) || "");
        return terminalContext(lines.join("\n"));
      };
      term.onScroll(() => setScrolled(term.buffer.active.viewportY < term.buffer.active.baseY));
      function connect() {
        if (signal.aborted) return;
        const url = new URL(path + "/socket", window.location.href);
        url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
        url.searchParams.set("after", String(offset));
        const ws = new WebSocket(url);
        socket = ws;
        ws.binaryType = "arraybuffer";
        ws.onopen = sendSize;
        ws.onmessage = (event) => {
          if (signal.aborted) return;
          if (event.data instanceof ArrayBuffer) {
            offset += event.data.byteLength;
            term.write(new Uint8Array(event.data));
            return;
          }
          const frame = JSON.parse(String(event.data)) as {
            terminal: TerminalInfo;
            offset: number;
            gap: boolean;
          };
          const initializing = term.options.disableStdin;
          latest = frame.terminal;
          ended = frame.terminal.ended;
          writable = !ended && !frame.terminal.task && !frame.terminal.control;
          term.options.disableStdin = !writable;
          retry = 0;
          offset = frame.offset;
          if (frame.gap) {
            term.reset();
            term.writeln("[较早的终端输出已超出回放窗口]");
          }
          setStatus(ended ? "远端 Shell 已结束" : "");
          callbacks.current.onInfo(frame.terminal);
          const owner = document.activeElement?.closest("[data-terminal-id]");
          if (initializing && writable && callbacks.current.focused &&
              !document.activeElement?.closest('[data-terminal-tab][data-editing="true"]') &&
              (!owner || owner.contains(node)))
            term.focus();
        };
        ws.onclose = async () => {
          writable = false;
          if (signal.aborted || ended) return;
          term.options.disableStdin = true;
          setStatus("连接中断，正在接回原会话…");
          try {
            await get<TerminalInfo>(path, { signal });
          } catch (cause) {
            if (signal.aborted) return;
            if (cause instanceof APIError && [401, 403, 404, 428].includes(cause.status)) {
              setStatus("连接已结束，可在此服务器新建终端");
              callbacks.current.onInfo({
                ...latest,
                ended: true,
                control: undefined,
                task: undefined,
                ready: false,
              });
              return;
            }
          }
          if (!signal.aborted)
            timer = window.setTimeout(connect, Math.min(8000, 500 * 2 ** Math.min(retry++, 4)));
        };
      }
      dispose = () => {
        window.clearTimeout(timer);
        observer.disconnect();
        socket?.close();
        term.dispose();
        terminal.current = null;
      };
      connect();
    }
    void mount().catch((cause) => {
      if (!signal.aborted) setStatus(errorMessage(cause));
    });
    return () => {
      controller.abort();
      dispose?.();
    };
  }, [path, readScreen]);

  useEffect(() => {
    const owner = document.activeElement?.closest("[data-terminal-id]");
    if (focused && !info.task && !info.control && (!owner || owner.contains(container.current)))
      terminal.current?.focus();
  }, [focused, info.task, info.control]);

  return (
    <div className="relative min-h-0 min-w-0 flex-1 bg-[#101820] p-3 sm:p-4">
      <div
        ref={container}
        aria-label={info.host + " 交互终端"}
        className="h-full min-w-0"
      />
      {status && (
        <span
          role="status"
          className="absolute bottom-2 left-3 rounded bg-[#24323c] px-2 py-1 text-xs text-slate-100"
        >
          {status}
        </span>
      )}
      {scrolled && (
        <button
          onClick={() => terminal.current?.scrollToBottom()}
          className="absolute bottom-2 right-4 flex items-center gap-1 rounded bg-slate-700 px-2 py-1 text-xs text-white"
        >
          <ArrowDown size={14} />
          回到实时输出
        </button>
      )}
    </div>
  );
}
