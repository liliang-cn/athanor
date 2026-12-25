import { useCallback, useEffect, useState } from "react";
import {
  Activity,
  AlertTriangle,
  CheckCircle2,
  Loader2,
  RefreshCw,
} from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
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
import { GradeBadge } from "@/components/grade-badge";
import { healthApi } from "@/lib/api";
import { GRADES, type BrainHealthSummary, type GraphHealthReport } from "@/lib/types";

function when(at?: string): string {
  if (!at) return "";
  const d = new Date(at);
  return Number.isNaN(d.getTime()) ? at : d.toLocaleString();
}

function pct(ratio: number): string {
  return `${Math.round(ratio * 100)}%`;
}

export function Health() {
  const [windowDays, setWindowDays] = useState<string>("default");
  const [data, setData] = useState<BrainHealthSummary | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const days = windowDays === "default" ? undefined : Number(windowDays);
      const res = await healthApi.get(days);
      setData(res);
      setError(null);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setLoading(false);
    }
  }, [windowDays]);

  useEffect(() => {
    void load();
  }, [load]);

  const alerts = data?.alerts ?? [];
  const errors = data?.errors ?? [];

  return (
    <div className="space-y-6">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2.5">
          <h1 className="text-xl font-semibold tracking-tight">Health</h1>
          {data && (
            <Badge
              className={
                data.healthy
                  ? "bg-verified/15 text-verified border-verified/30 border font-mono text-xs"
                  : "bg-refused/15 text-refused border-refused/30 border font-mono text-xs"
              }
            >
              {data.healthy ? (
                <CheckCircle2 className="size-3.5" aria-hidden />
              ) : (
                <AlertTriangle className="size-3.5" aria-hidden />
              )}
              {data.healthy ? "Healthy" : "Degraded"}
            </Badge>
          )}
          {data?.checked_at && (
            <span className="text-muted-foreground text-xs tabular-nums">
              <time dateTime={data.checked_at}>{when(data.checked_at)}</time>
            </span>
          )}
        </div>
        <div className="flex items-center gap-2">
          <Select value={windowDays} onValueChange={setWindowDays}>
            <SelectTrigger className="w-44" aria-label="Window">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="default">Default window</SelectItem>
              <SelectItem value="7">7 days</SelectItem>
              <SelectItem value="14">14 days</SelectItem>
              <SelectItem value="30">30 days</SelectItem>
            </SelectContent>
          </Select>
          <Button variant="ghost" size="sm" onClick={load} disabled={loading}>
            {loading ? <Loader2 className="size-4 animate-spin" /> : <RefreshCw className="size-4" />}
            Refresh
          </Button>
        </div>
      </header>

      {error && <LoadFailed what="Health" error={error} />}
      {loading && !data && <Skeleton className="h-64 w-full" />}

      {data && (
        <>
          {(alerts.length > 0 || errors.length > 0) && (
            <Alert variant="destructive">
              <AlertTriangle className="size-4" aria-hidden />
              <AlertTitle>
                {alerts.length > 0
                  ? `${alerts.length} active ${alerts.length === 1 ? "alert" : "alerts"}`
                  : "Health errors"}
              </AlertTitle>
              <AlertDescription className="space-y-1">
                {alerts.length > 0 && (
                  <div className="flex flex-wrap gap-1.5 pt-1">
                    {alerts.map((a) => (
                      <Badge
                        key={a}
                        variant="outline"
                        className="border-refused/40 text-refused font-mono text-xs"
                      >
                        {a}
                      </Badge>
                    ))}
                  </div>
                )}
                {errors.map((err) => (
                  <p key={err} className="font-mono text-xs break-words">
                    {err}
                  </p>
                ))}
              </AlertDescription>
            </Alert>
          )}

          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <StatCard label="Loaded Graphs" value={data.loaded_graphs} />
            <StatCard
              label="Active CDC Follows"
              value={data.active_follows}
              sub={`${data.total_follows} total`}
            />
            <StatCard label="Ledger Decisions" value={data.ledger_decisions} />
            <StatCard
              label="Active Alerts"
              value={alerts.length}
              accent={alerts.length > 0 ? "text-refused" : "text-verified"}
            />
          </div>

          <Card>
            <CardHeader>
              <CardTitle className="text-base">Contract Tally</CardTitle>
            </CardHeader>
            <CardContent>
              {!data.contract_tally ? (
                <Empty className="py-2">No contract tally available.</Empty>
              ) : (
                <div className="space-y-3">
                  <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
                    {GRADES.map((g) => {
                      const slice = data.contract_tally![g];
                      return (
                        <div
                          key={g}
                          className="flex items-baseline justify-between gap-3 rounded-lg border p-3"
                        >
                          <GradeBadge grade={g} />
                          <div className="shrink-0 text-right tabular-nums">
                            <div className="text-base leading-none font-medium">
                              {slice?.nodes ?? 0}
                              <span className="text-muted-foreground ml-1 text-xs font-normal">
                                nodes
                              </span>
                            </div>
                            <div className="text-muted-foreground mt-1 text-xs">
                              {slice?.edges ?? 0} edges
                            </div>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                  {data.contract_tally.bookkeeping && (
                    <div className="text-muted-foreground flex items-baseline justify-between rounded-lg border border-dashed px-3 py-2 text-xs tabular-nums">
                      <span className="font-mono font-medium">bookkeeping</span>
                      <span>
                        {data.contract_tally.bookkeeping.nodes} nodes ·{" "}
                        {data.contract_tally.bookkeeping.edges} edges
                      </span>
                    </div>
                  )}
                  {data.contract_tally.unknown &&
                    Object.keys(data.contract_tally.unknown).length > 0 && (
                      <div className="flex flex-wrap gap-2">
                        {Object.entries(data.contract_tally.unknown).map(([grade, slice]) => (
                          <Badge
                            key={grade}
                            variant="outline"
                            className="text-refused font-mono text-xs"
                          >
                            {grade}: {slice.nodes}n / {slice.edges}e
                          </Badge>
                        ))}
                      </div>
                    )}
                </div>
              )}
            </CardContent>
          </Card>

          {data.graph_health && (
            <GraphHealthPanel report={data.graph_health} checkedAt={data.checked_at} />
          )}
        </>
      )}
    </div>
  );
}

function StatCard({
  label,
  value,
  sub,
  accent,
}: {
  label: string;
  value: number;
  sub?: string;
  accent?: string;
}) {
  return (
    <Card>
      <CardContent className="pt-4">
        <p className="text-muted-foreground text-xs">{label}</p>
        <div className="mt-1.5 flex items-baseline gap-2 tabular-nums">
          <span className={`text-2xl font-semibold tracking-tight ${accent ?? ""}`}>{value}</span>
          {sub && <span className="text-muted-foreground text-xs">{sub}</span>}
        </div>
      </CardContent>
    </Card>
  );
}

function GraphHealthPanel({
  report,
  checkedAt,
}: {
  report: GraphHealthReport;
  checkedAt: string;
}) {
  const producers = report.growth?.producers ?? [];
  const violations = report.temporal?.violations ?? [];
  const topOut = report.degree?.top_out ?? [];
  const topIn = report.degree?.top_in ?? [];

  return (
    <Card>
      <CardHeader className="flex-row flex-wrap items-center justify-between gap-2 space-y-0">
        <CardTitle className="flex items-center gap-2 text-base">
          <Activity className="size-4" aria-hidden />
          Graph Health
        </CardTitle>
        <div className="text-muted-foreground flex flex-wrap items-center gap-3 text-xs tabular-nums">
          <span>window {report.window_days}d</span>
          <span>
            checked <time dateTime={report.now || checkedAt}>{when(report.now || checkedAt)}</time>
          </span>
        </div>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          <CheckTile
            title="Embedder"
            alert={
              report.embedder.configured &&
              (!report.embedder.healthy || report.embedder.memories_without_vector > 0)
            }
          >
            <div className="space-y-1 text-xs tabular-nums">
              <div className="flex justify-between">
                <span className="text-muted-foreground">Status</span>
                <span className="font-mono">
                  {!report.embedder.configured
                    ? "unconfigured"
                    : report.embedder.healthy
                      ? "healthy"
                      : "failing"}
                </span>
              </div>
              <div className="flex justify-between">
                <span className="text-muted-foreground">Pending vectors</span>
                <span>{report.embedder.memories_without_vector}</span>
              </div>
              {report.embedder.last_error && (
                <p className="text-destructive pt-1 font-mono break-words">
                  {report.embedder.last_error}
                </p>
              )}
            </div>
          </CheckTile>

          <CheckTile title="Degree" alert={report.degree.alert}>
            <div className="space-y-1 text-xs tabular-nums">
              <div className="flex justify-between">
                <span className="text-muted-foreground">Median out</span>
                <span>{report.degree.median_out.toFixed(1)}</span>
              </div>
              <div className="flex justify-between">
                <span className="text-muted-foreground">Median in</span>
                <span>{report.degree.median_in.toFixed(1)}</span>
              </div>
              <div className="flex justify-between">
                <span className="text-muted-foreground">Hubs (out / in)</span>
                <span>
                  {topOut.filter((n) => n.hub).length} / {topIn.filter((n) => n.hub).length}
                </span>
              </div>
            </div>
          </CheckTile>

          <CheckTile title="Temporal Invariants" alert={report.temporal.alert}>
            <div className="space-y-1 text-xs tabular-nums">
              <div className="flex justify-between">
                <span className="text-muted-foreground">Violations</span>
                <span className={violations.length > 0 ? "text-refused font-medium" : ""}>
                  {violations.length}
                </span>
              </div>
              <div className="flex justify-between">
                <span className="text-muted-foreground">Single-valued types</span>
                <span>{report.temporal.single_valued_types?.length ?? 0}</span>
              </div>
            </div>
          </CheckTile>

          {report.freshness && (
            <CheckTile title="Freshness" alert={false}>
              <div className="space-y-1 text-xs tabular-nums">
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Live nodes</span>
                  <span>{report.freshness.live_nodes}</span>
                </div>
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Median age</span>
                  <span>{report.freshness.median_age_hours.toFixed(1)}h</span>
                </div>
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Max age</span>
                  <span>{report.freshness.max_age_hours.toFixed(1)}h</span>
                </div>
              </div>
            </CheckTile>
          )}

          {report.recall_latency && (
            <CheckTile title="Recall Latency" alert={false}>
              <div className="space-y-1 text-xs tabular-nums">
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Samples</span>
                  <span>{report.recall_latency.sample_count}</span>
                </div>
                <div className="flex justify-between">
                  <span className="text-muted-foreground">p50 / p95 / p99</span>
                  <span>
                    {report.recall_latency.p50_ms} / {report.recall_latency.p95_ms} /{" "}
                    {report.recall_latency.p99_ms} ms
                  </span>
                </div>
              </div>
            </CheckTile>
          )}

          {report.ontology_coverage && (
            <CheckTile title="Ontology Coverage" alert={false}>
              <div className="space-y-1 text-xs tabular-nums">
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Coverage</span>
                  <span>{pct(report.ontology_coverage.coverage_ratio)}</span>
                </div>
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Objects</span>
                  <span>
                    {report.ontology_coverage.populated_object_types} /{" "}
                    {report.ontology_coverage.declared_object_types}
                  </span>
                </div>
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Links</span>
                  <span>
                    {report.ontology_coverage.populated_link_types} /{" "}
                    {report.ontology_coverage.declared_link_types}
                  </span>
                </div>
              </div>
            </CheckTile>
          )}

          {report.temporal_coverage && (
            <CheckTile title="Temporal Coverage" alert={false}>
              <div className="space-y-1 text-xs tabular-nums">
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Active / Closed</span>
                  <span>
                    {report.temporal_coverage.active_relations} /{" "}
                    {report.temporal_coverage.closed_relations}
                  </span>
                </div>
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Timed ratio</span>
                  <span>{pct(report.temporal_coverage.timed_relation_ratio)}</span>
                </div>
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Supersedes edges</span>
                  <span>{report.temporal_coverage.memory_supersedes_edges}</span>
                </div>
              </div>
            </CheckTile>
          )}

          <CheckTile title="Supersession" alert={report.supersession.alert}>
            <div className="space-y-1 text-xs tabular-nums">
              <div className="flex justify-between">
                <span className="text-muted-foreground">Active days</span>
                <span>{report.supersession.days?.length ?? 0}</span>
              </div>
              <div className="flex justify-between">
                <span className="text-muted-foreground">Spikes</span>
                <span>{report.supersession.days?.filter((d) => d.spike).length ?? 0}</span>
              </div>
            </div>
          </CheckTile>
        </div>

        {producers.length > 0 && (
          <div className="space-y-2">
            <h3 className="text-sm font-medium">Producer Growth</h3>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Producer</TableHead>
                  <TableHead className="text-right">Nodes</TableHead>
                  <TableHead className="text-right">Edges</TableHead>
                  <TableHead className="text-right">Peak</TableHead>
                  <TableHead className="text-right">Baseline</TableHead>
                  <TableHead>Status</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {producers.map((p) => (
                  <TableRow key={p.producer}>
                    <TableCell className="font-mono text-xs">{p.producer}</TableCell>
                    <TableCell className="text-right tabular-nums">{p.nodes}</TableCell>
                    <TableCell className="text-right tabular-nums">{p.edges}</TableCell>
                    <TableCell className="text-right tabular-nums">
                      {p.peak}
                      {p.peak_day && (
                        <span className="text-muted-foreground ml-1 text-xs">({p.peak_day})</span>
                      )}
                    </TableCell>
                    <TableCell className="text-right tabular-nums">
                      {p.baseline_median.toFixed(1)}
                    </TableCell>
                    <TableCell>
                      {p.spike ? (
                        <Badge className="bg-refused/15 text-refused font-mono text-xs">spike</Badge>
                      ) : (
                        <Badge variant="secondary" className="font-mono text-xs">
                          ok
                        </Badge>
                      )}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}

        {violations.length > 0 && (
          <div className="space-y-2">
            <h3 className="text-refused text-sm font-medium">Temporal Violations</h3>
            <div className="space-y-1.5">
              {violations.map((v, i) => (
                <div
                  key={`${v.subject}-${v.relation}-${i}`}
                  className="border-refused/40 bg-refused/5 rounded-md border p-2.5 font-mono text-xs"
                >
                  <span className="text-refused font-medium">{v.kind}</span> · {v.subject} —
                  {v.relation}→ {(v.objects ?? v.edge_ids).join(", ")}
                </div>
              ))}
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  );
}

function CheckTile({
  title,
  alert,
  children,
}: {
  title: string;
  alert: boolean;
  children: React.ReactNode;
}) {
  return (
    <div
      className={
        alert ? "border-refused/50 bg-refused/5 rounded-lg border p-3" : "rounded-lg border p-3"
      }
    >
      <div className="mb-2 flex items-center justify-between gap-2">
        <span className="text-xs font-medium">{title}</span>
        <span
          className={
            alert
              ? "bg-refused/15 text-refused rounded px-1.5 py-0.5 font-mono text-[10px]"
              : "bg-verified/15 text-verified rounded px-1.5 py-0.5 font-mono text-[10px]"
          }
        >
          {alert ? "alert" : "ok"}
        </span>
      </div>
      {children}
    </div>
  );
}
