type Row = Record<string, any>;
export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
  }
}
export function createApi(token: () => string, expire: () => void) {
  return async function api(path: string, data?: Row) {
    const csrf = token();
    const res = await fetch("/api/" + path, {
      signal: path === "runtime" ? AbortSignal.timeout?.(8000) : undefined,
      method: data ? "POST" : "GET",
      headers: {
        "Content-Type": "application/json",
        "X-CSRF-Token": csrf,
      },
      body: data ? JSON.stringify(data) : undefined,
    });
    if (csrf !== token()) throw new ApiError(401, "会话已变更，请重新加载");
    if (res.status === 401) {
      expire();
    }
    if (res.status === 412 && path === "save") return { confirmOffline: true };
    if (!res.ok) throw new ApiError(res.status, await res.text());
    return res.json();
  };
}
