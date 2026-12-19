import { useEffect, useState } from "react";
import {
  Calculator,
  ChevronLeft,
  ChevronRight,
  CircleAlert,
  Database,
  RefreshCw,
  Search,
} from "lucide-react";
import { toast } from "sonner";
import { api, report, tokens } from "@/api";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import {
  Pagination,
  PaginationContent,
  PaginationItem,
} from "@/components/ui/pagination";
import { Spinner } from "@/components/ui/spinner";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";

interface Rates {
  input: number;
  output: number;
  reasoning?: number;
  cache_read: number | null;
  cache_write: number | null;
}

interface Price extends Rates {
  model: string;
  tiers?: (Rates & { tier: { size: number } })[];
}

interface PricingStatus {
  prices: Price[];
  updated_at: number;
  refreshing: boolean;
  pending: number;
  error?: string;
  job: {
    running: boolean;
    processed: number;
    priced: number;
    skipped: number;
    error?: string;
  };
}

type Action = "refresh" | "reprice";
const pageSize = 20;
const usd = new Intl.NumberFormat("en-US", {
  style: "currency",
  currency: "USD",
  maximumFractionDigits: 10,
});

export default function Pricing() {
  const [data, setData] = useState<PricingStatus>();
  const [failed, setFailed] = useState(false);
  const [submitting, setSubmitting] = useState<Action>();
  const [query, setQuery] = useState("");
  const [page, setPage] = useState(1);

  useEffect(() => {
    if (submitting) return;
    let timer: number;
    let request: AbortController | undefined;
    let reported = false;
    async function load() {
      window.clearTimeout(timer);
      request?.abort();
      if (document.hidden) return;
      request = new AbortController();
      const { signal } = request;
      let delay = 5000;
      try {
        const result = await api<PricingStatus>("/pricing", { signal });
        if (signal.aborted) return;
        setData(result);
        setFailed(false);
        reported = false;
        delay = result.refreshing || result.job.running ? 1500 : 30000;
      } catch (error) {
        if (signal.aborted) return;
        if (!reported) report(error);
        reported = true;
        setFailed(true);
      } finally {
        if (!signal.aborted) timer = window.setTimeout(load, delay);
      }
    }
    void load();
    document.addEventListener("visibilitychange", load);
    return () => {
      window.clearTimeout(timer);
      request?.abort();
      document.removeEventListener("visibilitychange", load);
    };
  }, [submitting]);

  async function start(action: Action) {
    setSubmitting(action);
    try {
      await api(`/pricing/${action}`, { method: "POST" });
      toast.success(
        action === "refresh" ? "已提交价格刷新任务" : "已提交重算任务",
      );
    } catch (error) {
      report(error);
    } finally {
      setSubmitting(undefined);
    }
  }

  const prices = data?.prices ?? [];
  const term = query.trim().toLowerCase();
  const filtered = term
    ? prices.filter((price) => price.model.toLowerCase().includes(term))
    : prices;
  const pages = Math.max(1, Math.ceil(filtered.length / pageSize));
  const current = Math.min(page, pages);
  const rows = filtered.slice((current - 1) * pageSize, current * pageSize);
  const job = data?.job;
  const refreshing = data?.refreshing || submitting === "refresh";
  const running = job?.running || submitting === "reprice";
  const busy = refreshing || running;

  return (
    <div className="space-y-5">
      {failed && (
        <Alert variant="destructive">
          <CircleAlert />
          <AlertTitle>无法读取价格和任务状态</AlertTitle>
          <AlertDescription>
            {data ? "暂时显示上次读取的数据，正在重试。" : "正在重试。"}
          </AlertDescription>
        </Alert>
      )}
      <div className="grid gap-5 lg:grid-cols-2">
        <Card className="min-w-0">
          <CardHeader className="items-center">
            <CardTitle className="flex items-center gap-2">
              <Database className="size-4 text-blue-400" />
              价格同步
            </CardTitle>
            <CardAction className="row-span-1">
              <Button
                variant="outline"
                size="sm"
                onClick={() => start("refresh")}
                disabled={busy || !data || failed}
              >
                {refreshing ? <Spinner /> : <RefreshCw />}
                {refreshing ? "刷新中" : "刷新价格"}
              </Button>
            </CardAction>
            <CardDescription className="col-span-full">
              每小时从 models.dev 同步，价格变更后自动补算。
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-2">
            <div className="flex items-baseline gap-2">
              <span className="text-3xl font-semibold">
                {data ? prices.length.toLocaleString("zh-CN") : "—"}
              </span>
              <span className="text-sm text-muted-foreground">个模型</span>
            </div>
            <p className="text-sm text-muted-foreground">
              {data?.updated_at
                ? `上次同步成功：${new Date(data.updated_at * 1000).toLocaleString("zh-CN")}`
                : data
                  ? "尚未同步价格"
                  : "—"}
            </p>
            {data?.error && (
              <Alert variant="destructive">
                <CircleAlert />
                <AlertTitle>价格同步失败</AlertTitle>
                <AlertDescription className="break-all">
                  {data.error}
                </AlertDescription>
              </Alert>
            )}
          </CardContent>
        </Card>
        <Card className="min-w-0">
          <CardHeader className="items-center">
            <CardTitle className="flex items-center gap-2">
              <Calculator className="size-4 text-blue-400" />
              费用重算
            </CardTitle>
            <CardAction className="row-span-1">
              <Button
                size="sm"
                disabled={busy || failed || !data?.pending || !prices.length}
                onClick={() => start("reprice")}
              >
                {running ? <Spinner /> : <Calculator />}
                {running ? "重算中" : "手动重算"}
              </Button>
            </CardAction>
            <CardDescription className="col-span-full">
              仅处理未计价记录，仍缺少价格的记录会跳过。
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-2" role="status">
            <div className="flex flex-wrap items-baseline gap-2">
              <span className="text-3xl font-semibold">
                {data?.pending.toLocaleString("zh-CN") ?? "—"}
              </span>
              <span className="text-sm text-muted-foreground">条待计价</span>
              {running ? (
                <Badge variant="secondary">运行中</Badge>
              ) : job && !job.error && (job.processed > 0 || !data?.pending) ? (
                <Badge className="bg-emerald-500/10 text-emerald-400">
                  {job.processed > 0 ? "上次重算已完成" : "无需补算"}
                </Badge>
              ) : null}
            </div>
            {job && (
              <p className="text-sm text-muted-foreground">
                {running ? "本次" : "上次"}已处理{" "}
                {job.processed.toLocaleString("zh-CN")} · 补算{" "}
                {job.priced.toLocaleString("zh-CN")} · 跳过{" "}
                {job.skipped.toLocaleString("zh-CN")}
              </p>
            )}
            {job?.error && (
              <Alert variant="destructive">
                <CircleAlert />
                <AlertTitle>重算失败</AlertTitle>
                <AlertDescription className="break-all">
                  {job.error}
                </AlertDescription>
              </Alert>
            )}
          </CardContent>
        </Card>
      </div>
      <Card className="min-w-0 gap-4">
        <CardHeader className="flex flex-wrap items-center justify-between gap-4">
          <div className="space-y-2">
            <CardTitle>模型价格</CardTitle>
            <CardDescription className="col-span-full">
              美元 / 百万 Token · 用于估算 API
              等值费用，不代表实际账单。「—」表示未提供价格。
            </CardDescription>
          </div>
          <div className="relative w-full sm:w-64">
            <Search className="pointer-events-none absolute top-2.5 left-3 size-4 text-muted-foreground" />
            <Input
              className="pl-9"
              type="search"
              value={query}
              placeholder="搜索模型 ID"
              aria-label="搜索模型 ID"
              onChange={(event) => {
                setQuery(event.target.value);
                setPage(1);
              }}
            />
          </div>
        </CardHeader>
        <CardContent className="min-w-0">
          <Table aria-label="模型单价（美元 / 百万 Token）">
            <TableHeader>
              <TableRow>
                <TableHead>模型 ID</TableHead>
                {["输入", "输出", "缓存读取", "缓存写入"].map((label) => (
                  <TableHead key={label} className="text-right">
                    {label}
                  </TableHead>
                ))}
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((price) =>
                [price, ...(price.tiers ?? [])].map((rate) => {
                  const threshold = "tier" in rate ? rate.tier.size : undefined;
                  return (
                    <TableRow key={`${price.model}:${threshold ?? "base"}`}>
                      <TableCell className="min-w-40 max-w-sm py-3 whitespace-normal">
                        {threshold ? (
                          <span
                            className="text-xs text-muted-foreground"
                            aria-label={`${price.model} 输入超过 ${threshold} Token`}
                          >
                            输入 &gt; {tokens(threshold)} Token
                          </span>
                        ) : (
                          <code className="text-xs break-all">
                            {price.model}
                          </code>
                        )}
                      </TableCell>
                      {(
                        [
                          "input",
                          "output",
                          "cache_read",
                          "cache_write",
                        ] as const
                      ).map((key) => (
                        <TableCell key={key} className="text-right">
                          {rate[key] == null ? (
                            <span className="text-muted-foreground">—</span>
                          ) : (
                            usd.format(rate[key])
                          )}
                          {key === "output" &&
                            rate.reasoning != null &&
                            rate.reasoning !== rate.output && (
                              <p className="text-xs text-muted-foreground">
                                推理 {usd.format(rate.reasoning)}
                              </p>
                            )}
                        </TableCell>
                      ))}
                    </TableRow>
                  );
                }),
              )}
              {!rows.length && (
                <TableRow>
                  <TableCell
                    colSpan={5}
                    className="h-28 text-center whitespace-normal text-muted-foreground"
                  >
                    {!data ? (
                      failed ? (
                        "读取失败"
                      ) : (
                        <Spinner
                          className="mx-auto"
                          aria-label="正在加载价格"
                        />
                      )
                    ) : prices.length ? (
                      "没有匹配的模型，请更换搜索词。"
                    ) : refreshing ? (
                      "正在同步价格…"
                    ) : (
                      "暂无价格，请刷新价格。"
                    )}
                  </TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </CardContent>
        {data && (
          <CardFooter className="flex-wrap justify-between gap-3 text-sm text-muted-foreground">
            <span>
              {term ? "匹配" : "共"} {filtered.length.toLocaleString("zh-CN")}{" "}
              个模型
            </span>
            {pages > 1 && (
              <Pagination aria-label="模型价格分页" className="mx-0 w-auto">
                <PaginationContent>
                  <PaginationItem>
                    <Button
                      size="icon-sm"
                      variant="outline"
                      aria-label="上一页"
                      disabled={current === 1}
                      onClick={() => setPage(current - 1)}
                    >
                      <ChevronLeft />
                    </Button>
                  </PaginationItem>
                  <PaginationItem className="px-3">
                    {current} / {pages}
                  </PaginationItem>
                  <PaginationItem>
                    <Button
                      size="icon-sm"
                      variant="outline"
                      aria-label="下一页"
                      disabled={current === pages}
                      onClick={() => setPage(current + 1)}
                    >
                      <ChevronRight />
                    </Button>
                  </PaginationItem>
                </PaginationContent>
              </Pagination>
            )}
          </CardFooter>
        )}
      </Card>
    </div>
  );
}
