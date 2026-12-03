import { decodePresentationSnapshot } from "@/types/presentation";
import { decodeQueueItems } from "@/types/events";
import type { SessionDetail, SessionSummary } from "@/types/chat";
import { del, get, post } from "./client";

export function listSessions() {
  return get<{ sessions: SessionSummary[] }>("/api/fkteams/sessions");
}

export function createSession(title = "") {
  return post<{ session_id: string }>("/api/fkteams/sessions", { title });
}

export function openAssistant() {
  return post<SessionSummary>("/api/fkteams/assistant", {});
}

export function getAssistant() {
  return get<SessionSummary>("/api/fkteams/assistant");
}

export function clearAssistantContext() {
  return post<{ session_id: string }>("/api/fkteams/assistant/clear", {});
}

export async function getSession(sessionID: string, signal?: AbortSignal) {
  const session = await get<Omit<SessionDetail, "queue"> & { queue?: unknown }>(`/api/fkteams/sessions/${encodeURIComponent(sessionID)}`, { signal });
  return { ...session, view: decodePresentationSnapshot(session.view), queue: decodeQueueItems(session.queue) };
}

export function getToolResult(sessionID: string, resultID: string, signal?: AbortSignal) {
  return get<{ id: string; content: string }>(`/api/fkteams/sessions/${encodeURIComponent(sessionID)}/tool-results/${encodeURIComponent(resultID)}`, { signal });
}

export function deleteSession(sessionID: string) {
  return del<{ session_id: string }>(`/api/fkteams/sessions/${encodeURIComponent(sessionID)}`);
}

export function renameSession(sessionID: string, title: string) {
  return post<{ session_id: string; title: string }>("/api/fkteams/sessions/rename", { session_id: sessionID, title });
}

export function favoriteSession(sessionID: string, favorite: boolean) {
  return post<{ session_id: string; favorite: boolean }>("/api/fkteams/sessions/favorite", { session_id: sessionID, favorite });
}

export function updateSessionAgent(sessionID: string, agent: string) {
  return post<{ session_id: string }>("/api/fkteams/sessions/agent", { session_id: sessionID, agent });
}
