// 同一份提交在应答丢失后可用相同的键重试。表单内容变化时换用新键。
export function jobRequest(previous: { body: string; key: string }, body: string) {
  if (previous.body === body && previous.key) return previous;
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  return { body, key: Array.from(bytes, b => b.toString(16).padStart(2, "0")).join("") };
}
