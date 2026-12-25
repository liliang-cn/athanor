import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import {
  AlertTriangle,
  ArrowRight,
  Camera,
  GitCompareArrows,
  Loader2,
  RefreshCw,
  Trash2,
} from "lucide-react";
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
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Empty, LoadFailed } from "@/components/empty";
import { GradeBadge } from "@/components/grade-badge";
import { snapshotsApi } from "@/lib/api";
import { useSession } from "@/lib/session";
import {
  GRADES,
  type Snapshot,
  type SnapshotChange,
  type SnapshotChangeKind,
  type SnapshotDiff,
  type SnapshotState,
} from "@/lib/types";

const STATE_STYLE: Record<SnapshotState, string> = {
  kept: "bg-verified/15 text-verified",
  dropped: "bg-muted text-muted-foreground line-through",
};

function when(at?: string): string {
  if (!at) return "";
  const d = new Date(at);
  return Number.isNaN(d.getTime()) ? at : d.toLocaleString();
}

function deltaText(from: number, to: number): string {
  const diff = to - from;
  if (diff === 0) return "0";
  return diff > 0 ? `+${diff}` : `${diff}`;
}

export function Snapshots() {
  const { session } = useSession();
  const canWrite = session?.can_write ?? true;
  const defaultBy = session?.actor ?? "";

  const [stateFilter, setStateFilter] = useState<SnapshotState>("kept");
  const [snapshots, setSnapshots] = useState<Snapshot[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);

  const [takeOpen, setTakeOpen] = useState(false);
  const [dropTarget, setDropTarget] = useState<Snapshot | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await snapshotsApi.list({ state: stateFilter, limit: 200 });
      setSnapshots(res.snapshots ?? []);
      setError(null);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setLoading(false);
    }
  }, [stateFilter]);

  useEffect(() => {
    void load();
  }, [load]);

  return (
    <div className="space-y-6">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-xl font-semibold tracking-tight">Snapshots</h1>
        <div className="flex flex-wrap items-center gap-2">
          <Select value={stateFilter} onValueChange={(v) => setStateFilter(v as SnapshotState)}>
            <SelectTrigger className="w-32" aria-label="State">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="kept">kept</SelectItem>
              <SelectItem value="dropped">dropped</SelectItem>
            </SelectContent>
          </Select>
          {canWrite && (
            <Button size="sm" onClick={() => setTakeOpen(true)}>
              <Camera className="size-4" aria-hidden /> Take snapshot
            </Button>
          )}
          <Button variant="ghost" size="sm" onClick={load} disabled={loading}>
            {loading ? <Loader2 className="size-4 animate-spin" /> : <RefreshCw className="size-4" />}
            Refresh
          </Button>
        </div>
      </header>

      <TakeSnapshotDialog
        open={takeOpen}
        onOpenChange={setTakeOpen}
        defaultBy={defaultBy}
        onTaken={load}
      />

      {dropTarget && (
        <DropSnapshotDialog
          snapshot={dropTarget}
          defaultBy={defaultBy}
          onClose={() => setDropTarget(null)}
          onDropped={() => {
            setDropTarget(null);
            void load();
          }}
        />
      )}

      {snapshots && snapshots.length >= 2 && <CompareSnapshots snapshots={snapshots} />}

      {error && <LoadFailed what="Snapshots" error={error} />}
      {loading && !snapshots && <Skeleton className="h-48 w-full" />}
      {snapshots && !error && snapshots.length === 0 && (
        <Empty>No {stateFilter} snapshots.</Empty>
      )}

      {snapshots && snapshots.length > 0 && (
        <div className="space-y-3">
          {snapshots.map((snap) => (
            <SnapshotCard
              key={snap.name}
              snapshot={snap}
              canWrite={canWrite}
              onDrop={() => setDropTarget(snap)}
            />
          ))}
        </div>
      )}
    </div>
  );
}

function SnapshotCard({
  snapshot: s,
  canWrite,
  onDrop,
}: {
  snapshot: Snapshot;
  canWrite: boolean;
  onDrop: () => void;
}) {
  const ontologies = Object.entries(s.footing?.ontologies ?? {});
  return (
    <Card>
      <CardContent className="space-y-3 pt-4">
        <div className="flex flex-wrap items-center gap-2">
          <span className="font-mono text-sm font-semibold">{s.name}</span>
          <span className={`rounded px-1.5 py-0.5 text-xs font-medium ${STATE_STYLE[s.state]}`}>
            {s.state}
          </span>
          <span className="text-muted-foreground text-xs tabular-nums">
            <time dateTime={s.at}>{when(s.at)}</time>
          </span>
          <span className="text-muted-foreground font-mono text-xs">
            by {s.by || s.actor}
            {s.by && s.actor && s.by !== s.actor ? ` (${s.actor})` : ""}
          </span>
          {canWrite && s.state === "kept" && (
            <Button
              variant="ghost"
              size="sm"
              className="ml-auto h-7 px-2 text-xs"
              onClick={onDrop}
            >
              <Trash2 className="size-3.5" aria-hidden /> Drop
            </Button>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-4 text-sm tabular-nums">
          <div>
            <span className="font-medium">{s.counts.nodes}</span>{" "}
            <span className="text-muted-foreground text-xs">nodes</span>
          </div>
          <div>
            <span className="font-medium">{s.counts.edges}</span>{" "}
            <span className="text-muted-foreground text-xs">edges</span>
          </div>
          <div>
            <span className="font-medium">{s.counts.orphans}</span>{" "}
            <span className="text-muted-foreground text-xs">orphans</span>
          </div>
          {s.footing?.load_count !== undefined && s.footing.load_count > 0 && (
            <div>
              <span className="font-medium">
                {s.footing.load_count}
                {s.footing.more_loads ? "+" : ""}
              </span>{" "}
              <span className="text-muted-foreground text-xs">loads</span>
            </div>
          )}
          {ontologies.map(([lineage, id]) => (
            <Badge key={lineage} variant="secondary" className="font-mono text-xs">
              {id}
            </Badge>
          ))}
        </div>

        <div className="flex flex-wrap gap-1.5">
          {GRADES.map((g) => {
            const slice = s.grades?.[g];
            const total = (slice?.nodes ?? 0) + (slice?.edges ?? 0);
            if (total === 0) return null;
            return (
              <div
                key={g}
                className="flex items-center gap-1.5 rounded-md border px-2 py-0.5 text-xs tabular-nums"
              >
                <GradeBadge grade={g} className="border-0 px-0 py-0" />
                <span>{total}</span>
              </div>
            );
          })}
        </div>

        {s.note && <p className="text-sm break-words">{s.note}</p>}
        {s.dropped_at && (
          <p className="text-muted-foreground text-xs">
            dropped by <span className="font-mono">{s.dropped_by || s.dropped_actor}</span>{" "}
            <time dateTime={s.dropped_at}>{when(s.dropped_at)}</time>
            {s.drop_note ? ` — ${s.drop_note}` : ""}
          </p>
        )}
      </CardContent>
    </Card>
  );
}

function CompareSnapshots({ snapshots }: { snapshots: Snapshot[] }) {
  // Sort oldest -> newest so default from/to runs forwards.
  const chronological = useMemo(
    () => [...snapshots].sort((a, b) => a.at.localeCompare(b.at)),
    [snapshots],
  );

  const [fromName, setFromName] = useState<string>(chronological[0]?.name ?? "");
  const [toName, setToName] = useState<string>(
    chronological[chronological.length - 1]?.name ?? "",
  );
  const [diff, setDiff] = useState<SnapshotDiff | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    const names = new Set(chronological.map((s) => s.name));
    if (!names.has(fromName)) setFromName(chronological[0]?.name ?? "");
    if (!names.has(toName)) setToName(chronological[chronological.length - 1]?.name ?? "");
  }, [chronological, fromName, toName]);

  const compare = async (cursor?: string) => {
    if (!fromName || !toName) return;
    setBusy(true);
    setError(null);
    try {
      const res = await snapshotsApi.diff({ from: fromName, to: toName, limit: 100, cursor });
      if (cursor && diff) {
        setDiff({
          ...res,
          changes: [...diff.changes, ...res.changes],
          counts: {
            added: diff.counts.added + res.counts.added,
            withdrawn: diff.counts.withdrawn + res.counts.withdrawn,
            regraded: diff.counts.regraded + res.counts.regraded,
            changed: diff.counts.changed + res.counts.changed,
            fell: diff.counts.fell + res.counts.fell,
          },
        });
      } else {
        setDiff(res);
      }
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const groups = useMemo(() => {
    const buckets: Record<SnapshotChangeKind, SnapshotChange[]> = {
      regraded: [],
      added: [],
      withdrawn: [],
      changed: [],
    };
    for (const c of diff?.changes ?? []) {
      buckets[c.kind].push(c);
    }
    // Sort grade drops first inside regraded.
    buckets.regraded.sort((a, b) => Number(Boolean(b.fell)) - Number(Boolean(a.fell)));
    return buckets;
  }, [diff]);

  const defaultTab: SnapshotChangeKind =
    (diff?.counts.regraded ?? 0) > 0
      ? "regraded"
      : (diff?.counts.added ?? 0) > 0
        ? "added"
        : (diff?.counts.withdrawn ?? 0) > 0
          ? "withdrawn"
          : "changed";

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <GitCompareArrows className="size-4" aria-hidden />
          Compare snapshots
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="flex flex-wrap items-end gap-3">
          <div className="min-w-44 flex-1 space-y-1.5">
            <Label htmlFor="diff-from">From</Label>
            <Select value={fromName} onValueChange={setFromName}>
              <SelectTrigger id="diff-from" className="w-full font-mono text-xs">
                <SelectValue placeholder="Earlier snapshot" />
              </SelectTrigger>
              <SelectContent>
                {chronological.map((s) => (
                  <SelectItem key={s.name} value={s.name} className="font-mono text-xs">
                    {s.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <div className="min-w-44 flex-1 space-y-1.5">
            <Label htmlFor="diff-to">To</Label>
            <Select value={toName} onValueChange={setToName}>
              <SelectTrigger id="diff-to" className="w-full font-mono text-xs">
                <SelectValue placeholder="Later snapshot" />
              </SelectTrigger>
              <SelectContent>
                {chronological.map((s) => (
                  <SelectItem key={s.name} value={s.name} className="font-mono text-xs">
                    {s.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <Button onClick={() => compare()} disabled={busy || !fromName || !toName}>
            {busy && <Loader2 className="size-4 animate-spin" />}
            Compare
          </Button>
        </div>

        {error && <p className="text-destructive text-sm break-words">{error}</p>}

        {diff && (
          <div className="space-y-4 border-t pt-4">
            <div className="flex flex-wrap items-center gap-3 text-xs tabular-nums">
              <span className="font-mono font-medium">{diff.from.name}</span>
              <ArrowRight className="text-muted-foreground size-3.5" aria-hidden />
              <span className="font-mono font-medium">{diff.to.name}</span>
              <span className="text-muted-foreground">
                nodes {deltaText(diff.from.counts.nodes, diff.to.counts.nodes)}
              </span>
              <span className="text-muted-foreground">
                edges {deltaText(diff.from.counts.edges, diff.to.counts.edges)}
              </span>
              {diff.counts.fell > 0 && (
                <Badge className="bg-refused/15 text-refused hover:bg-refused/20 border-refused/30 border font-mono text-xs">
                  <AlertTriangle className="size-3" aria-hidden /> {diff.counts.fell} grade{" "}
                  {diff.counts.fell === 1 ? "drop" : "drops"}
                </Badge>
              )}
            </div>

            <Tabs key={`${diff.from.name}:${diff.to.name}`} defaultValue={defaultTab}>
              <TabsList className="flex-wrap">
                <TabsTrigger value="regraded" className="gap-1.5">
                  Regraded
                  <Badge
                    variant="secondary"
                    className={
                      diff.counts.fell > 0
                        ? "bg-refused/15 text-refused font-mono text-xs"
                        : "font-mono text-xs"
                    }
                  >
                    {diff.counts.regraded}
                  </Badge>
                </TabsTrigger>
                <TabsTrigger value="added" className="gap-1.5">
                  Added
                  <Badge variant="secondary" className="font-mono text-xs">
                    {diff.counts.added}
                  </Badge>
                </TabsTrigger>
                <TabsTrigger value="withdrawn" className="gap-1.5">
                  Withdrawn
                  <Badge variant="secondary" className="font-mono text-xs">
                    {diff.counts.withdrawn}
                  </Badge>
                </TabsTrigger>
                <TabsTrigger value="changed" className="gap-1.5">
                  Changed
                  <Badge variant="secondary" className="font-mono text-xs">
                    {diff.counts.changed}
                  </Badge>
                </TabsTrigger>
              </TabsList>

              {(["regraded", "added", "withdrawn", "changed"] as const).map((kind) => (
                <TabsContent key={kind} value={kind} className="mt-3 space-y-2">
                  {groups[kind].length === 0 ? (
                    <Empty className="py-3">No {kind} records.</Empty>
                  ) : (
                    groups[kind].map((c) => <DiffChangeRow key={`${c.edge ? "e" : "n"}:${c.id}`} change={c} />)
                  )}
                </TabsContent>
              ))}
            </Tabs>

            {diff.truncated && diff.next_cursor && (
              <Button
                variant="outline"
                size="sm"
                onClick={() => compare(diff.next_cursor)}
                disabled={busy}
              >
                {busy && <Loader2 className="size-4 animate-spin" />}
                Load more
              </Button>
            )}
          </div>
        )}
      </CardContent>
    </Card>
  );
}

function DiffChangeRow({ change: c }: { change: SnapshotChange }) {
  const dropped = c.kind === "regraded" && Boolean(c.fell);
  return (
    <div
      className={
        dropped
          ? "border-refused/50 bg-refused/5 rounded-lg border p-3"
          : "rounded-lg border p-3"
      }
    >
      <div className="flex flex-wrap items-center gap-2">
        <Badge variant="outline" className="font-mono text-xs">
          {c.edge ? "edge" : "node"}
        </Badge>
        {c.type && (
          <Badge variant="secondary" className="font-mono text-xs">
            {c.type}
          </Badge>
        )}
        {dropped && (
          <Badge className="bg-refused/15 text-refused border-refused/30 border font-mono text-xs">
            <AlertTriangle className="size-3" aria-hidden /> grade drop
          </Badge>
        )}
        <span className="min-w-0 flex-1 text-sm break-words">
          {c.edge
            ? `${c.from ?? "?"} —${c.type ?? ""}→ ${c.to ?? "?"}`
            : c.label || c.id}
        </span>
      </div>
      <div className="mt-2 flex flex-wrap items-center gap-2 text-xs">
        {c.kind === "regraded" ? (
          <>
            <GradeBadge grade={c.was_grade || "untagged"} />
            <ArrowRight className="text-muted-foreground size-3.5" aria-hidden />
            <GradeBadge grade={c.now_grade || "untagged"} />
          </>
        ) : c.kind === "withdrawn" ? (
          <GradeBadge grade={c.was_grade || "untagged"} />
        ) : (
          <GradeBadge grade={c.now_grade || "untagged"} />
        )}
        <span className="text-muted-foreground ml-auto font-mono">{c.id}</span>
      </div>
    </div>
  );
}

function TakeSnapshotDialog({
  open,
  onOpenChange,
  defaultBy,
  onTaken,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  defaultBy: string;
  onTaken: () => void;
}) {
  const [name, setName] = useState("");
  const [by, setBy] = useState(defaultBy);
  const [note, setNote] = useState("");
  const [replace, setReplace] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (open && !by && defaultBy) setBy(defaultBy);
  }, [open, by, defaultBy]);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim() || !by.trim()) return;
    setBusy(true);
    setError(null);
    try {
      await snapshotsApi.take({
        name: name.trim(),
        by: by.trim(),
        note: note.trim() || undefined,
        replace: replace || undefined,
      });
      setName("");
      setNote("");
      setReplace(false);
      onOpenChange(false);
      onTaken();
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
          <DialogTitle>Take snapshot</DialogTitle>
        </DialogHeader>
        <form onSubmit={submit} className="space-y-4">
          <div className="space-y-1.5">
            <Label htmlFor="snap-name">Name</Label>
            <Input
              id="snap-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="before-migration"
              required
              autoFocus
              spellCheck={false}
              className="font-mono"
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="snap-by">By</Label>
            <Input
              id="snap-by"
              value={by}
              onChange={(e) => setBy(e.target.value)}
              placeholder="name"
              required
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="snap-note">Note</Label>
            <Input
              id="snap-note"
              value={note}
              onChange={(e) => setNote(e.target.value)}
              placeholder="optional"
            />
          </div>
          <label className="flex items-center gap-2 text-sm">
            <input
              type="checkbox"
              checked={replace}
              onChange={(e) => setReplace(e.target.checked)}
            />
            <span>Replace existing name</span>
          </label>
          {error && <p className="text-destructive text-sm break-words">{error}</p>}
          <DialogFooter>
            <Button type="submit" disabled={busy}>
              {busy && <Loader2 className="size-4 animate-spin" />}
              Take snapshot
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function DropSnapshotDialog({
  snapshot,
  defaultBy,
  onClose,
  onDropped,
}: {
  snapshot: Snapshot;
  defaultBy: string;
  onClose: () => void;
  onDropped: () => void;
}) {
  const [by, setBy] = useState(defaultBy);
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!by.trim()) return;
    setBusy(true);
    setError(null);
    try {
      await snapshotsApi.drop(snapshot.name, {
        by: by.trim(),
        note: note.trim() || undefined,
      });
      onDropped();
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
          <DialogTitle className="font-mono text-base">Drop {snapshot.name}</DialogTitle>
        </DialogHeader>
        <form onSubmit={submit} className="space-y-4">
          <div className="space-y-1.5">
            <Label htmlFor="drop-by">By</Label>
            <Input
              id="drop-by"
              value={by}
              onChange={(e) => setBy(e.target.value)}
              placeholder="name"
              required
              autoFocus
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="drop-note">Note</Label>
            <Input
              id="drop-note"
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
            <Button type="submit" variant="destructive" disabled={busy}>
              {busy && <Loader2 className="size-4 animate-spin" />}
              Drop
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
