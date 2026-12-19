import { useEffect, useState, type FormEvent } from "react";
import {
  Activity,
  ArrowDownToLine,
  CircleCheck,
  Copy,
  Gauge,
  Play,
  Save,
  Server,
  Square,
  Terminal,
} from "lucide-react";
import { toast } from "sonner";
import { api, report } from "@/api";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Progress } from "@/components/ui/progress";
import { Separator } from "@/components/ui/separator";
import { Spinner } from "@/components/ui/spinner";

interface Concurrency {
  in_use: number;
  limit: number;
  queued: number;
}

interface GatewayStatus {
  route: string;
  protocol_version: string;
  active_responses: number;
  default_account: string;
  response_retention_hours: number;
  prompt_mode: string;
  prompt_harness?: string;
  concurrency: Concurrency;
}

interface Trace {
  enabled: boolean;
  session_id?: string;
  started_at?: string;
  connections: number;
  active_connections: number;
  ready: boolean;
  error?: string;
  last_stopped?: Trace;
}

function lastCapture(trace?: Trace) {
  return (
    trace?.last_stopped ??
    (trace?.session_id && !trace.enabled ? trace : undefined)
  );
}

function traceDelay(trace: Trace) {
  return trace.enabled || lastCapture(trace)?.active_connections ? 2000 : 10000;
}

function useGatewayPoll<T>(
  path: string,
  interval: number | ((value: T) => number),
  paused = false,
) {
  const [data, setData] = useState<T>();
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    if (paused) return;
    let timer: number;
    let request: AbortController | undefined;
    let reported = false;
    async function poll() {
      window.clearTimeout(timer);
      request?.abort();
      if (document.hidden) return;
      request = new AbortController();
      const { signal } = request;
      let delay = 5000;
      try {
        const value = await api<T>(path, { signal });
        if (signal.aborted) return;
        setData(value);
        setFailed(false);
        reported = false;
        delay = typeof interval === "number" ? interval : interval(value);
      } catch (error) {
        if (signal.aborted) return;
        if (!reported) report(error);
        reported = true;
        setFailed(true);
      } finally {
        if (!signal.aborted) timer = window.setTimeout(poll, delay);
      }
    }
    void poll();
    document.addEventListener("visibilitychange", poll);
    return () => {
      window.clearTimeout(timer);
      request?.abort();
      document.removeEventListener("visibilitychange", poll);
    };
  }, [path, interval, paused]);
  return { data, setData, failed };
}

async function copyText(text: string) {
  try {
    if (!navigator.clipboard)
      throw new Error("当前浏览器无法访问剪贴板，请手动复制。");
    await navigator.clipboard.writeText(text);
    toast.success("已复制到剪贴板");
  } catch (error) {
    report(error);
  }
}

export default function Gateway() {
  const [draft, setDraft] = useState<string>();
  const [saving, setSaving] = useState(false);
  const [changing, setChanging] = useState(false);
  const [downloading, setDownloading] = useState(false);
  const { data: status, failed: offline } = useGatewayPoll<GatewayStatus>(
    "/status",
    15000,
  );
  const concurrency = useGatewayPoll<Concurrency>("/concurrency", 2000, saving);
  const stats = concurrency.data ?? status?.concurrency;
  const {
    data: trace,
    setData: setTrace,
    failed: traceFailed,
  } = useGatewayPoll<Trace>("/trace/status", traceDelay, changing);
  const archive = lastCapture(trace);
  const errors = [...new Set([trace?.error, archive?.error].filter(Boolean))];
  const base = `${location.origin}/v1`;
  const example = `curl ${base}/responses \\
  -H "Authorization: Bearer $AGP_API_KEY" \\
  -H "Content-Type: application/json" \\
  -d '{"model":"MODEL_FROM_CATALOG","input":"Hello","stream":true}'`;

  async function saveLimit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (saving || draft === undefined || !stats || concurrency.failed) return;
    setSaving(true);
    try {
      const updated = await api<Concurrency>("/concurrency", {
        method: "POST",
        body: JSON.stringify({ max_concurrency: Number(draft) }),
      });
      concurrency.setData(updated);
      setDraft(undefined);
      toast.success(`并发上限已保存为 ${updated.limit}`);
    } catch (error) {
      report(error);
    } finally {
      setSaving(false);
    }
  }

  async function toggleTrace() {
    if (!trace || changing || traceFailed) return;
    setChanging(true);
    try {
      setTrace(
        await api<Trace>(trace.enabled ? "/trace/stop" : "/trace/start", {
          method: "POST",
        }),
      );
    } catch (error) {
      report(error);
    } finally {
      setChanging(false);
    }
  }

  async function download() {
    if (!archive?.ready || !archive.session_id || downloading) return;
    const id = archive.session_id;
    setDownloading(true);
    try {
      const response = await fetch(
        `/admin/trace/download/${encodeURIComponent(id)}`,
        {
          credentials: "same-origin",
          headers: { "X-Agp-Admin": "1" },
          cache: "no-store",
          redirect: "error",
        },
      );
      if (response.status === 401)
        window.dispatchEvent(new Event("session-expired"));
      if (!response.ok) {
        const body = await response.json().catch(() => null);
        throw new Error(
          body?.error?.message || `追踪下载失败 (${response.status})`,
        );
      }
      const url = URL.createObjectURL(await response.blob());
      const link = document.createElement("a");
      link.href = url;
      link.download = `antigravity-trace-${id}.zip`;
      document.body.appendChild(link);
      link.click();
      link.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (error) {
      report(error);
    } finally {
      setDownloading(false);
    }
  }

  return (
    <div className="space-y-5">
      <div className="grid gap-5 lg:grid-cols-2">
        <Card className="min-w-0">
          <CardHeader className="items-center">
            <CardTitle className="flex items-center gap-2">
              <Server className="size-4 text-blue-400" />
              网关状态
            </CardTitle>
            <CardAction className="row-span-1">
              {offline ? (
                <Badge variant="destructive">连接中断</Badge>
              ) : status ? (
                <Badge className="bg-emerald-500/10 text-emerald-400">
                  <CircleCheck />
                  已连接
                </Badge>
              ) : (
                <Spinner aria-label="正在连接网关" />
              )}
            </CardAction>
          </CardHeader>
          <CardContent className="space-y-4">
            <div className="flex items-center gap-2">
              <code className="min-w-0 break-all text-sm text-blue-400">
                {base}
              </code>
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label="复制 API 地址"
                onClick={() => copyText(base)}
              >
                <Copy />
              </Button>
            </div>
            <dl className="grid grid-cols-2 gap-x-4 gap-y-3 text-sm">
              {[
                ["路由", status?.route.toUpperCase()],
                ["协议版本", status?.protocol_version],
                ["活跃响应", status?.active_responses],
                [
                  "响应保留时间",
                  status && `${status.response_retention_hours} 小时`,
                ],
                ["默认账号", status && (status.default_account || "未设置")],
                [
                  "提示词模式",
                  status &&
                    [status.prompt_mode, status.prompt_harness]
                      .filter(Boolean)
                      .join(" · "),
                ],
              ].map(([label, value]) => (
                <div key={label} className="space-y-1">
                  <dt className="text-xs text-muted-foreground">{label}</dt>
                  <dd className="font-medium break-all tabular-nums">
                    {value ?? "—"}
                  </dd>
                </div>
              ))}
            </dl>
          </CardContent>
        </Card>
        <Card className="min-w-0">
          <CardHeader className="items-center">
            <CardTitle className="flex items-center gap-2">
              <Gauge className="size-4 text-blue-400" />
              请求并发
            </CardTitle>
            <CardAction className="row-span-1">
              <Badge variant="secondary">
                {concurrency.failed
                  ? "更新失败"
                  : `排队 ${stats?.queued ?? "—"}`}
              </Badge>
            </CardAction>
          </CardHeader>
          <CardContent className="space-y-6">
            <div className="space-y-3">
              <div className="flex items-baseline gap-2 tabular-nums">
                <span className="text-3xl font-semibold">
                  {stats?.in_use ?? "—"}
                </span>
                <span className="text-sm text-muted-foreground">
                  / {stats?.limit ?? "—"} 个并发名额已占用
                </span>
              </div>
              <Progress
                aria-label="并发使用率"
                value={
                  stats && Math.min(100, (100 * stats.in_use) / stats.limit)
                }
              />
            </div>
            <form className="space-y-2" onSubmit={saveLimit}>
              <Label htmlFor="limit">并发上限</Label>
              <div className="flex flex-wrap gap-2">
                <Input
                  id="limit"
                  className="min-w-20 flex-1"
                  type="number"
                  min={1}
                  max={1024}
                  step={1}
                  required
                  value={draft ?? stats?.limit ?? ""}
                  disabled={!stats || saving || concurrency.failed}
                  onChange={(event) => setDraft(event.target.value)}
                />
                <Button
                  type="submit"
                  disabled={
                    !stats ||
                    saving ||
                    concurrency.failed ||
                    draft === undefined ||
                    Number(draft) === stats.limit
                  }
                >
                  {saving ? <Spinner /> : <Save />}保存上限
                </Button>
              </div>
              <p className="text-xs text-muted-foreground">
                可设置 1–1024，保存后立即生效，重启后保留。
              </p>
            </form>
          </CardContent>
        </Card>
      </div>
      <Card>
        <CardHeader className="items-center">
          <CardTitle className="flex items-center gap-2">
            <Activity className="size-4 text-blue-400" />
            连接追踪
          </CardTitle>
          <CardAction className="row-span-1">
            {traceFailed ? (
              <Badge variant="destructive">状态不可用</Badge>
            ) : !trace ? (
              <Spinner aria-label="正在读取追踪状态" />
            ) : trace.enabled ? (
              <Badge className="bg-emerald-500/10 text-emerald-400">
                追踪中
              </Badge>
            ) : (
              <Badge variant="secondary">
                {archive?.active_connections ? "归档中" : "已关闭"}
              </Badge>
            )}
          </CardAction>
          <CardDescription className="col-span-full break-words">
            追踪包含请求和响应正文、提示词、工具参数及模型输出。请妥善保管归档。
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <p role="status" className="text-sm tabular-nums">
              {traceFailed ? (
                "无法获取追踪状态，正在重试。"
              ) : trace?.enabled ? (
                <>
                  已记录 {trace.connections} 个连接，{trace.active_connections}{" "}
                  个仍在进行
                  {trace.started_at &&
                    ` · 开始于 ${new Date(trace.started_at).toLocaleString("zh-CN")}`}
                </>
              ) : (
                "复现问题前开始追踪，停止后可下载 ZIP。"
              )}
            </p>
            <Button
              variant={trace?.enabled ? "outline" : "default"}
              disabled={!trace || changing || traceFailed}
              onClick={toggleTrace}
            >
              {changing ? <Spinner /> : trace?.enabled ? <Square /> : <Play />}
              {trace?.enabled ? "停止追踪" : "开始追踪"}
            </Button>
          </div>
          {archive && (
            <>
              <Separator />
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="min-w-0 space-y-1 text-sm">
                  <p>
                    上次归档 · {archive.connections} 个连接{" "}
                    <span
                      className={
                        archive.ready
                          ? "text-emerald-400"
                          : "text-muted-foreground"
                      }
                    >
                      {archive.ready
                        ? "可下载"
                        : `等待 ${archive.active_connections} 个连接结束`}
                    </span>
                  </p>
                  <code className="block text-xs break-all text-muted-foreground">
                    {archive.session_id}
                  </code>
                </div>
                <Button
                  variant="outline"
                  disabled={!archive.ready || downloading || traceFailed}
                  onClick={download}
                >
                  {downloading ? <Spinner /> : <ArrowDownToLine />}下载 ZIP
                </Button>
              </div>
            </>
          )}
          {errors.length > 0 && (
            <Alert variant="destructive">
              <AlertDescription className="break-all whitespace-pre-wrap">
                {errors.join("\n")}
              </AlertDescription>
            </Alert>
          )}
        </CardContent>
      </Card>
      <Card>
        <CardHeader className="items-center">
          <CardTitle className="flex items-center gap-2">
            <Terminal className="size-4 text-blue-400" />
            连接示例
          </CardTitle>
          <CardAction className="row-span-1">
            <Button
              size="sm"
              variant="outline"
              onClick={() => copyText(example)}
            >
              <Copy />
              复制命令
            </Button>
          </CardAction>
          <CardDescription className="col-span-full break-words">
            将 MODEL_FROM_CATALOG 替换为账号目录中的模型
            ID。若网关设置了密钥，请先设置 AGP_API_KEY 环境变量。
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <pre className="overflow-x-auto rounded-lg bg-muted/50 p-4 text-sm leading-6">
            <code>{example}</code>
          </pre>
          <p className="text-sm text-muted-foreground">
            也可用 CLI 的 <code className="text-foreground">client-config</code>{" "}
            命令生成 OpenCode 或 Pi 配置。
          </p>
        </CardContent>
      </Card>
    </div>
  );
}
