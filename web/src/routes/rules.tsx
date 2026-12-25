import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import {
  Archive,
  CheckCircle2,
  FlaskConical,
  Loader2,
  Play,
  Plus,
  RefreshCw,
  Send,
  X,
} from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Empty, LoadFailed } from "@/components/empty";
import { rulesApi } from "@/lib/api";
import { useSession } from "@/lib/session";
import type { Rule, RuleFiring, RuleState } from "@/lib/types";

const STATE_STYLE: Record<RuleState, string> = {
  draft: "bg-muted text-muted-foreground",
  published: "bg-verified/15 text-verified",
  retired: "bg-muted text-muted-foreground line-through",
};

function when(at?: string): string {
  if (!at) return "";
  const d = new Date(at);
  return Number.isNaN(d.getTime()) ? at : d.toLocaleString();
}

export function Rules() {
  const { session } = useSession();
  const canWrite = session?.can_write ?? true;
  const defaultBy = session?.actor ?? "";

  const [rules, setRules] = useState<Rule[] | null>(null);
  const [rulesError, setRulesError] = useState<string | null>(null);
  const [firings, setFirings] = useState<RuleFiring[] | null>(null);
  const [firingsError, setFiringsError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);

  const [lineageFilter, setLineageFilter] = useState<string>("__all__");
  const [stateFilter, setStateFilter] = useState<string>("__all__");
  const [draftOpen, setDraftOpen] = useState(false);
  const [lastFiring, setLastFiring] = useState<RuleFiring | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    const [rRes, fRes] = await Promise.allSettled([
      rulesApi.list(),
      rulesApi.firings({ limit: 50 }),
    ]);
    if (rRes.status === "fulfilled") {
      setRules(rRes.value.rules ?? []);
      setRulesError(null);
    } else {
      setRulesError((rRes.reason as Error).message);
    }
    if (fRes.status === "fulfilled") {
      setFirings(fRes.value.firings ?? []);
      setFiringsError(null);
    } else {
      setFiringsError((fRes.reason as Error).message);
    }
    setLoading(false);
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const lineages = useMemo(() => {
    const set = new Set((rules ?? []).map((r) => r.lineage));
    return [...set].sort();
  }, [rules]);

  const grouped = useMemo(() => {
    const list = (rules ?? []).filter((r) => {
      if (lineageFilter !== "__all__" && r.lineage !== lineageFilter) return false;
      if (stateFilter !== "__all__" && r.state !== stateFilter) return false;
      return true;
    });
    const sorted = [...list].sort((a, b) => b.created_at.localeCompare(a.created_at));
    const map = new Map<string, Rule[]>();
    for (const r of sorted) {
      const bucket = map.get(r.lineage);
      if (bucket) bucket.push(r);
      else map.set(r.lineage, [r]);
    }
    return [...map.entries()].sort(([a], [b]) => a.localeCompare(b));
  }, [rules, lineageFilter, stateFilter]);

  return (
    <div className="space-y-6">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-xl font-semibold tracking-tight">Rules</h1>
        <div className="flex flex-wrap items-center gap-2">
          {lineages.length > 0 && (
            <Select value={lineageFilter} onValueChange={setLineageFilter}>
              <SelectTrigger className="w-40" aria-label="Lineage">
                <SelectValue placeholder="Lineage" />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="__all__">All lineages</SelectItem>
                {lineages.map((l) => (
                  <SelectItem key={l} value={l}>
                    {l}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
          <Select value={stateFilter} onValueChange={setStateFilter}>
            <SelectTrigger className="w-32" aria-label="State">
              <SelectValue placeholder="State" />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="__all__">All states</SelectItem>
              <SelectItem value="published">published</SelectItem>
              <SelectItem value="draft">draft</SelectItem>
              <SelectItem value="retired">retired</SelectItem>
            </SelectContent>
          </Select>
          {canWrite && (
            <Button size="sm" onClick={() => setDraftOpen(true)}>
              <Plus className="size-4" aria-hidden /> Draft rule
            </Button>
          )}
          <Button variant="ghost" size="sm" onClick={load} disabled={loading}>
            {loading ? <Loader2 className="size-4 animate-spin" /> : <RefreshCw className="size-4" />}
            Refresh
          </Button>
        </div>
      </header>

      <DraftRuleDialog open={draftOpen} onOpenChange={setDraftOpen} onCreated={load} />

      {lastFiring && (
        <FiringPreviewCard firing={lastFiring} onDismiss={() => setLastFiring(null)} />
      )}

      {rulesError && <LoadFailed what="Rules" error={rulesError} />}
      {loading && !rules && <Skeleton className="h-48 w-full" />}
      {rules && !rulesError && grouped.length === 0 && (
        <Empty>No rules declared.</Empty>
      )}

      {grouped.length > 0 && (
        <div className="space-y-4">
          {grouped.map(([lineage, items]) => (
            <Card key={lineage}>
              <CardHeader className="flex-row items-center justify-between space-y-0">
                <CardTitle className="flex items-center gap-2 font-mono text-base">
                  <span>{lineage}</span>
                  <Badge variant="secondary" className="font-sans text-xs">
                    {items.length}
                  </Badge>
                </CardTitle>
              </CardHeader>
              <CardContent className="space-y-3">
                {items.map((rule) => (
                  <RuleRow
                    key={rule.id}
                    rule={rule}
                    canWrite={canWrite}
                    defaultBy={defaultBy}
                    onChanged={load}
                    onFired={(f) => {
                      setLastFiring(f);
                      if (!f.dry_run) void load();
                    }}
                  />
                ))}
              </CardContent>
            </Card>
          ))}
        </div>
      )}

      <Card>
        <CardHeader>
          <CardTitle className="text-base">Recent firings</CardTitle>
        </CardHeader>
        <CardContent>
          {firingsError && <LoadFailed what="Firings" error={firingsError} />}
          {loading && !firings && <Skeleton className="h-32 w-full" />}
          {firings && !firingsError && firings.length === 0 && <Empty>No firings yet.</Empty>}
          {firings && firings.length > 0 && (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Rule</TableHead>
                  <TableHead>By</TableHead>
                  <TableHead className="text-right">Derived</TableHead>
                  <TableHead>Scope</TableHead>
                  <TableHead>Mode</TableHead>
                  <TableHead>At</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {firings.map((f, idx) => {
                  const derivedCount = f.edges?.length ?? f.created?.length ?? 0;
                  return (
                    <TableRow
                      key={f.act ?? `${f.rule}-${f.at}-${idx}`}
                      className="cursor-pointer"
                      onClick={() => setLastFiring(f)}
                    >
                      <TableCell className="font-mono text-xs">{f.rule}</TableCell>
                      <TableCell className="font-mono text-xs">
                        {f.by}
                        {f.actor && f.actor !== f.by && (
                          <span className="text-muted-foreground"> ({f.actor})</span>
                        )}
                      </TableCell>
                      <TableCell className="text-right tabular-nums">
                        {derivedCount}
                        {(f.unchanged?.length ?? 0) > 0 && (
                          <span className="text-muted-foreground ml-1 text-xs">
                            ({f.unchanged?.length} unchanged)
                          </span>
                        )}
                      </TableCell>
                      <TableCell className="text-muted-foreground font-mono text-xs">
                        {f.document || "whole graph"}
                      </TableCell>
                      <TableCell>
                        {f.dry_run ? (
                          <Badge variant="outline" className="text-held font-mono text-xs">
                            dry_run
                          </Badge>
                        ) : (
                          <Badge variant="secondary" className="font-mono text-xs">
                            applied
                          </Badge>
                        )}
                      </TableCell>
                      <TableCell className="text-muted-foreground text-xs tabular-nums">
                        <time dateTime={f.at}>{when(f.at)}</time>
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>
    </div>
  );
}

function RuleRow({
  rule,
  canWrite,
  defaultBy,
  onChanged,
  onFired,
}: {
  rule: Rule;
  canWrite: boolean;
  defaultBy: string;
  onChanged: () => void;
  onFired: (firing: RuleFiring) => void;
}) {
  const [signAction, setSignAction] = useState<"publish" | "retire" | null>(null);
  const [applyMode, setApplyMode] = useState<"dry_run" | "apply" | null>(null);

  return (
    <div className="space-y-2.5 rounded-lg border p-3">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-mono text-sm font-medium">{rule.id}</span>
        <span className={`rounded px-1.5 py-0.5 text-xs font-medium ${STATE_STYLE[rule.state]}`}>
          {rule.state}
        </span>
        {rule.parent && (
          <span className="text-muted-foreground font-mono text-xs">from {rule.parent}</span>
        )}
        <div className="ml-auto flex flex-wrap items-center gap-1.5">
          {canWrite && rule.state !== "retired" && (
            <Button variant="outline" size="sm" onClick={() => setApplyMode("dry_run")}>
              <FlaskConical className="size-3.5" aria-hidden /> Dry-run
            </Button>
          )}
          {canWrite && rule.state === "published" && (
            <Button size="sm" onClick={() => setApplyMode("apply")}>
              <Play className="size-3.5" aria-hidden /> Apply
            </Button>
          )}
          {canWrite && rule.state !== "published" && (
            <Button variant="outline" size="sm" onClick={() => setSignAction("publish")}>
              <Send className="size-3.5" aria-hidden /> Publish
            </Button>
          )}
          {canWrite && rule.state !== "retired" && (
            <Button variant="ghost" size="sm" onClick={() => setSignAction("retire")}>
              <Archive className="size-3.5" aria-hidden /> Retire
            </Button>
          )}
        </div>
      </div>

      <pre className="bg-muted overflow-x-auto rounded-md px-3 py-2 font-mono text-xs whitespace-pre-wrap">
        {rule.text}
      </pre>

      <div className="text-muted-foreground flex flex-wrap gap-x-3 gap-y-1 text-xs">
        <span>
          drafted {rule.created_by ? `by ${rule.created_by} ` : ""}
          <time dateTime={rule.created_at}>{when(rule.created_at)}</time>
        </span>
        {rule.published_at && (
          <span>
            published {rule.published_by ? `by ${rule.published_by} ` : ""}
            <time dateTime={rule.published_at}>{when(rule.published_at)}</time>
          </span>
        )}
        {rule.retired_at && (
          <span>
            retired <time dateTime={rule.retired_at}>{when(rule.retired_at)}</time>
          </span>
        )}
        {rule.confidence !== undefined && rule.confidence > 0 && (
          <span className="font-mono">confidence={rule.confidence}</span>
        )}
        {rule.weight !== undefined && rule.weight > 0 && (
          <span className="font-mono">weight={rule.weight}</span>
        )}
      </div>

      {rule.note && <p className="text-sm break-words">{rule.note}</p>}

      {signAction && (
        <SignRuleDialog
          rule={rule}
          action={signAction}
          defaultBy={defaultBy}
          onClose={() => setSignAction(null)}
          onDone={() => {
            setSignAction(null);
            onChanged();
          }}
        />
      )}

      {applyMode && (
        <ApplyRuleDialog
          rule={rule}
          dryRun={applyMode === "dry_run"}
          defaultBy={defaultBy}
          onClose={() => setApplyMode(null)}
          onDone={(firing) => {
            setApplyMode(null);
            onFired(firing);
          }}
        />
      )}
    </div>
  );
}

function DraftRuleDialog({
  open,
  onOpenChange,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated: () => void;
}) {
  const [id, setId] = useState("");
  const [text, setText] = useState("");
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await rulesApi.draft({ id, text, note: note || undefined });
      setId("");
      setText("");
      setNote("");
      onOpenChange(false);
      onCreated();
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        onOpenChange(next);
        if (!next) setError(null);
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Draft rule</DialogTitle>
        </DialogHeader>
        <form onSubmit={submit} className="space-y-4">
          <div className="space-y-1.5">
            <Label htmlFor="rule-id">ID</Label>
            <Input
              id="rule-id"
              value={id}
              onChange={(e) => setId(e.target.value)}
              placeholder="lineage@1"
              required
              autoFocus
              spellCheck={false}
              className="font-mono"
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="rule-text">Horn clause</Label>
            <textarea
              id="rule-text"
              value={text}
              onChange={(e) => setText(e.target.value)}
              placeholder="IF manages(?a, ?b) AND manages(?b, ?c) THEN manages_chain(?a, ?c)"
              required
              rows={3}
              spellCheck={false}
              className="border-input bg-background placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-ring/50 flex w-full rounded-md border px-3 py-2 font-mono text-sm shadow-xs outline-none focus-visible:ring-[3px]"
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="rule-note">Note</Label>
            <Input
              id="rule-note"
              value={note}
              onChange={(e) => setNote(e.target.value)}
              placeholder="optional"
            />
          </div>
          {error && <p className="text-destructive text-sm break-words">{error}</p>}
          <DialogFooter>
            <Button type="submit" disabled={busy}>
              {busy && <Loader2 className="size-4 animate-spin" />}
              Draft
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function SignRuleDialog({
  rule,
  action,
  defaultBy,
  onClose,
  onDone,
}: {
  rule: Rule;
  action: "publish" | "retire";
  defaultBy: string;
  onClose: () => void;
  onDone: () => void;
}) {
  const [by, setBy] = useState(defaultBy);
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const payload = { by: by.trim() || undefined, note: note.trim() || undefined };
      if (action === "publish") {
        await rulesApi.publish(rule.id, payload);
      } else {
        await rulesApi.retire(rule.id, payload);
      }
      onDone();
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open onOpenChange={(next) => !next && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="font-mono text-base">
            {action === "publish" ? `Publish ${rule.id}` : `Retire ${rule.id}`}
          </DialogTitle>
        </DialogHeader>
        <form onSubmit={submit} className="space-y-4">
          <div className="space-y-1.5">
            <Label htmlFor="sign-by">By</Label>
            <Input
              id="sign-by"
              value={by}
              onChange={(e) => setBy(e.target.value)}
              placeholder="actor"
              autoFocus
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="sign-note">Note</Label>
            <Input
              id="sign-note"
              value={note}
              onChange={(e) => setNote(e.target.value)}
              placeholder="optional"
            />
          </div>
          {error && <p className="text-destructive text-sm break-words">{error}</p>}
          <DialogFooter>
            <Button type="button" variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={busy}>
              {busy && <Loader2 className="size-4 animate-spin" />}
              {action === "publish" ? "Publish" : "Retire"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function ApplyRuleDialog({
  rule,
  dryRun,
  defaultBy,
  onClose,
  onDone,
}: {
  rule: Rule;
  dryRun: boolean;
  defaultBy: string;
  onClose: () => void;
  onDone: (firing: RuleFiring) => void;
}) {
  const [by, setBy] = useState(defaultBy);
  const [document, setDocument] = useState("");
  const [note, setNote] = useState("");
  const [deleteExisting, setDeleteExisting] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!by.trim()) return;
    setBusy(true);
    setError(null);
    try {
      const firing = await rulesApi.apply(rule.id, {
        by: by.trim(),
        document: document.trim() || undefined,
        note: note.trim() || undefined,
        dry_run: dryRun,
        delete_existing: !dryRun && deleteExisting ? true : undefined,
      });
      onDone(firing);
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open onOpenChange={(next) => !next && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="font-mono text-base">
            {dryRun ? `Dry-run ${rule.id}` : `Apply ${rule.id}`}
          </DialogTitle>
        </DialogHeader>
        <form onSubmit={submit} className="space-y-4">
          <div className="space-y-1.5">
            <Label htmlFor="apply-by">By</Label>
            <Input
              id="apply-by"
              value={by}
              onChange={(e) => setBy(e.target.value)}
              placeholder="name"
              required
              autoFocus
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="apply-doc">Document scope</Label>
            <Input
              id="apply-doc"
              value={document}
              onChange={(e) => setDocument(e.target.value)}
              placeholder="optional (empty = whole graph)"
              spellCheck={false}
              className="font-mono"
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="apply-note">Note</Label>
            <Input
              id="apply-note"
              value={note}
              onChange={(e) => setNote(e.target.value)}
              placeholder="optional"
            />
          </div>
          {!dryRun && (
            <label className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={deleteExisting}
                onChange={(e) => setDeleteExisting(e.target.checked)}
              />
              <span>Delete existing derived edges first</span>
            </label>
          )}
          {error && <p className="text-destructive text-sm break-words">{error}</p>}
          <DialogFooter>
            <Button type="button" variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={busy}>
              {busy && <Loader2 className="size-4 animate-spin" />}
              {dryRun ? "Run dry-run" : "Apply"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function FiringPreviewCard({
  firing,
  onDismiss,
}: {
  firing: RuleFiring;
  onDismiss: () => void;
}) {
  const edges = firing.edges ?? [];
  return (
    <Card className={firing.dry_run ? "border-held/50" : "border-verified/50"}>
      <CardHeader className="flex-row items-center justify-between gap-2 space-y-0">
        <CardTitle className="flex flex-wrap items-center gap-2 text-base">
          {firing.dry_run ? (
            <FlaskConical className="text-held size-4" aria-hidden />
          ) : (
            <CheckCircle2 className="text-verified size-4" aria-hidden />
          )}
          <span className="font-mono">{firing.rule}</span>
          <Badge variant="outline" className="font-mono text-xs">
            {firing.dry_run ? "dry_run" : "applied"}
          </Badge>
        </CardTitle>
        <Button variant="ghost" size="icon" onClick={onDismiss} aria-label="Close">
          <X className="size-4" />
        </Button>
      </CardHeader>
      <CardContent className="space-y-3">
        <div className="flex flex-wrap gap-3 text-xs tabular-nums">
          <span>
            <span className="text-muted-foreground">by </span>
            <span className="font-mono">{firing.by}</span>
          </span>
          <span>
            <span className="text-muted-foreground">candidates </span>
            {firing.candidates}
          </span>
          <span>
            <span className="text-muted-foreground">iterations </span>
            {firing.iterations}
          </span>
          <span>
            <span className="text-muted-foreground">created </span>
            {firing.created?.length ?? 0}
          </span>
          <span>
            <span className="text-muted-foreground">unchanged </span>
            {firing.unchanged?.length ?? 0}
          </span>
          {(firing.deleted?.length ?? 0) > 0 && (
            <span>
              <span className="text-muted-foreground">deleted </span>
              {firing.deleted?.length}
            </span>
          )}
          {firing.document && (
            <span className="font-mono">
              <span className="text-muted-foreground font-sans">scope </span>
              {firing.document}
            </span>
          )}
        </div>

        {firing.ledger_error && (
          <Alert variant="destructive">
            <AlertTitle>Ledger error</AlertTitle>
            <AlertDescription className="font-mono text-xs">{firing.ledger_error}</AlertDescription>
          </Alert>
        )}

        {(firing.unresolved?.length ?? 0) > 0 && (
          <div className="text-held text-xs">
            Unresolved terms:{" "}
            <span className="font-mono">{firing.unresolved?.join(", ")}</span>
          </div>
        )}

        {edges.length === 0 ? (
          <Empty className="py-2">No derived edges.</Empty>
        ) : (
          <div className="max-h-72 space-y-1.5 overflow-auto">
            {edges.map((edge) => (
              <div
                key={edge.edge_id}
                className="flex flex-wrap items-center justify-between gap-2 rounded-md border px-2.5 py-1.5 font-mono text-xs"
              >
                <span className="break-words">
                  {edge.from} —{edge.type}→ {edge.to}
                </span>
                <div className="text-muted-foreground flex items-center gap-2">
                  {edge.confidence !== undefined && <span>{edge.confidence.toFixed(2)}</span>}
                  {edge.supports && edge.supports.length > 0 && (
                    <span>{edge.supports.length} supports</span>
                  )}
                </div>
              </div>
            ))}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
