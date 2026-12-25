import type {
  BrainHealthSummary,
  Rule,
  RuleApplyRequest,
  RuleDraftRequest,
  RuleFiring,
  RuleFiringList,
  RuleList,
  RulePublishResponse,
  RuleRetireResponse,
  RuleSignatureRequest,
  RuleState,
  SnapshotActionResponse,
  SnapshotDiff,
  SnapshotDropRequest,
  SnapshotList,
  SnapshotState,
  SnapshotTakeRequest,
} from "@/lib/types";

/**
 * The one way this app talks to Athanor.
 *
 * Every call carries the session cookie and nothing else: `credentials:
 * "same-origin"` is the default for same-origin fetch, and the cookie is
 * HttpOnly, so no code here can read or send the key itself. In development
 * Vite proxies these paths to the Go server (vite.config.ts) rather than
 * enabling CORS, because a cross-origin session cookie would have to be
 * SameSite=None and that is the property stopping CSRF against every write.
 */

/** What the server said when it refused. Carries the status so a caller can
 *  tell "you may not" from "that does not exist" without matching on text. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
    this.name = "ApiError";
  }
  get isUnauthorized() {
    return this.status === 401;
  }
  get isForbidden() {
    return this.status === 403;
  }
  get isNotFound() {
    return this.status === 404;
  }
  /** A conflict is the workflow refusing, not the server failing: a stale
   *  hash, an unsigned plan, a follow that already runs. Worth a distinct
   *  presentation, so it gets a distinct question. */
  get isConflict() {
    return this.status === 409;
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    ...init,
    headers: {
      ...(init?.body ? { "Content-Type": "application/json" } : {}),
      ...init?.headers,
    },
  });
  const text = await res.text();
  if (!res.ok) {
    let message = text || res.statusText;
    try {
      const parsed = JSON.parse(text) as { error?: string };
      if (parsed.error) message = parsed.error;
    } catch {
      // A non-JSON body is the message.
    }
    throw new ApiError(res.status, message);
  }
  if (!text) return undefined as T;
  return JSON.parse(text) as T;
}

export const api = {
  get: <T>(path: string) => request<T>(path),
  post: <T>(path: string, body?: unknown) =>
    request<T>(path, { method: "POST", body: body === undefined ? undefined : JSON.stringify(body) }),
  patch: <T>(path: string, body?: unknown) =>
    request<T>(path, { method: "PATCH", body: body === undefined ? undefined : JSON.stringify(body) }),
  /** A DELETE with a body, because the one destructive route in this product
   *  requires a signature and a reason and they have to travel with the verb
   *  rather than in a query string somebody's proxy would log. */
  del: <T>(path: string, body?: unknown) =>
    request<T>(path, { method: "DELETE", body: body === undefined ? undefined : JSON.stringify(body) }),
};

function qs(entries: Record<string, string | number | undefined>): string {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(entries)) {
    if (value !== undefined && String(value).trim() !== "") {
      params.set(key, String(value).trim());
    }
  }
  const s = params.toString();
  return s ? `?${s}` : "";
}

export const rulesApi = {
  list: (params?: { lineage?: string; state?: RuleState }) =>
    api.get<RuleList>(`/athanor/rules${qs({ lineage: params?.lineage, state: params?.state })}`),
  firings: (params?: { rule?: string; limit?: number }) =>
    api.get<RuleFiringList>(`/athanor/rules/firings${qs({ rule: params?.rule, limit: params?.limit })}`),
  draft: (req: RuleDraftRequest) => {
    const body: Record<string, unknown> = {
      id: req.id.trim(),
      text: req.text.trim(),
    };
    if (req.name?.trim()) body.name = req.name.trim();
    if (req.note?.trim()) body.note = req.note.trim();
    if (req.confidence !== undefined) body.confidence = req.confidence;
    if (req.weight !== undefined) body.weight = req.weight;
    return api.post<Rule>("/athanor/rules", body);
  },
  publish: (id: string, req: RuleSignatureRequest = {}) =>
    api.post<RulePublishResponse>(`/athanor/rules/${encodeURIComponent(id)}:publish`, req),
  retire: (id: string, req: RuleSignatureRequest = {}) =>
    api.post<RuleRetireResponse>(`/athanor/rules/${encodeURIComponent(id)}:retire`, req),
  apply: (id: string, req: RuleApplyRequest) =>
    api.post<RuleFiring>(`/athanor/rules/${encodeURIComponent(id)}:apply`, req),
};

export const snapshotsApi = {
  list: (params?: { state?: SnapshotState; limit?: number }) =>
    api.get<SnapshotList>(`/athanor/snapshots${qs({ state: params?.state, limit: params?.limit })}`),
  take: (req: SnapshotTakeRequest) =>
    api.post<SnapshotActionResponse>("/athanor/snapshots", req),
  drop: (name: string, req: SnapshotDropRequest) =>
    api.post<SnapshotActionResponse>(`/athanor/snapshots/${encodeURIComponent(name)}:drop`, req),
  diff: (params: {
    from: string;
    to: string;
    limit?: number;
    cursor?: string;
    node_types?: string;
    edge_types?: string;
  }) => api.get<SnapshotDiff>(`/athanor/snapshots/diff${qs(params)}`),
};

export const healthApi = {
  get: (windowDays?: number) =>
    api.get<BrainHealthSummary>(`/athanor/health${qs({ window_days: windowDays })}`),
};
