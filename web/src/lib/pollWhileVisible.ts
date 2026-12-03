// 返回延迟时继续轮询；返回空值时等到页面再次可见才刷新。
export function pollWhileVisible(
  refresh: (signal: AbortSignal) => Promise<number | void>,
  { finishInBackground = false } = {},
) {
  let active: AbortController | undefined;
  let timer: number | undefined;

  async function run() {
    if (document.hidden || active) return;
    const controller = new AbortController();
    active = controller;
    try {
      const delay = await refresh(controller.signal);
      if (!controller.signal.aborted && !document.hidden && delay !== undefined) {
        timer = window.setTimeout(run, delay);
      }
    } finally {
      if (active === controller) active = undefined;
    }
  }

  function cancel() {
    window.clearTimeout(timer);
    active?.abort();
    active = undefined;
  }

  function visibilityChanged() {
    window.clearTimeout(timer);
    if (document.hidden) {
      if (!finishInBackground) cancel();
    } else {
      void run();
    }
  }

  document.addEventListener("visibilitychange", visibilityChanged);
  void run();
  return () => {
    document.removeEventListener("visibilitychange", visibilityChanged);
    cancel();
  };
}
