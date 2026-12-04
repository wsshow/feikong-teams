import { APIError } from "@/api/client";
import { errorMessage } from "@/lib/errors";

export function hostFileURL(host: string, suffix = "") {
  return `/api/fkteams/remote/admin/hosts/${encodeURIComponent(host)}/file${suffix}`;
}

export async function readRemoteFile(host: string, name: string, signal: AbortSignal) {
  const query = new URLSearchParams({ path: "/" + name });
  const response = await fetch(hostFileURL(host) + "?" + query, { credentials: "same-origin", signal });
  if (!response.ok) {
    const body = await response.json().catch(() => null);
    throw new APIError(errorMessage(body?.message, "无法读取文件"), response.status);
  }
  return response.blob();
}

export function saveRemoteFile(blob: Blob, name: string) {
  const href = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = href;
  link.download = name.split("/").pop() || "download";
  link.click();
  window.setTimeout(() => URL.revokeObjectURL(href), 1000);
}
