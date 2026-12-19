import { useEffect, useState, useMemo } from "react";
import {
  addDays,
  format,
  startOfDay,
  subDays,
  subHours,
  subMonths,
} from "date-fns";
import { zhCN } from "date-fns/locale";
import type { DateRange } from "react-day-picker";
import {
  ArrowDown,
  CalendarDays,
  ChartSpline,
  ChevronDown,
  Users,
  Sun,
  Sparkles,
  Layers,
  RefreshCw,
} from "lucide-react";
import { LineChart, CartesianGrid, Line, XAxis, YAxis } from "recharts";
import {
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
} from "@/components/ui/chart";
import {
  Popover,
  PopoverTrigger,
  PopoverContent,
} from "@/components/ui/popover";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardTitle,
  CardHeader,
  CardFooter,
} from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Calendar } from "@/components/ui/calendar";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  Table,
  TableHeader,
  TableRow,
  TableCell,
  TableHead,
  TableBody,
} from "@/components/ui/table";
import { Skeleton } from "@/components/ui/skeleton";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import {
  api,
  tokens,
  money,
  accountName,
  type Account,
  type Usage,
  type Metrics,
} from "@/api";
const presets = ["24 小时", "当日", "昨天", "一周", "一个月"];
const chartConfig = {
  cost: { label: "费用", color: "#79b2ff" },
  rate: { label: "缓存命中率", color: "#45d9b8" },
};
const rate = (m: Metrics) => (m.input ? (100 * m.read) / m.input : null);
const percent = (v: number | null) => (v == null ? "—" : v.toFixed(1) + "%");
const amount = (m: Metrics) =>
  m.requests && m.requests === m.missing ? null : m.cost;
const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
function windowFor(range: string, dates?: DateRange) {
  const now = new Date(),
    day = startOfDay(now);
  switch (range) {
    case "当日":
      return [day, now];
    case "昨天":
      return [subDays(day, 1), day];
    case "一周":
      return [subDays(day, 6), now];
    case "一个月":
      return [addDays(subMonths(day, 1), 1), now];
    case "自定义":
      return [dates!.from!, new Date(Math.min(+now, +addDays(dates!.to!, 1)))];
    default:
      return [subHours(now, 24), now];
  }
}
export default function UsagePage({
  accounts,
  selected,
  select,
  refresh,
  pricing,
}: {
  accounts: Account[];
  selected: string[];
  select: (v: string[]) => void;
  refresh: number;
  pricing: () => void;
}) {
  const [range, setRange] = useState(presets[0]),
    [pool, setPool] = useState("all"),
    [draft, setDraft] = useState<DateRange>(),
    [dates, setDates] = useState<DateRange>(),
    [open, setOpen] = useState(false);
  const [report, setReport] = useState<Usage>(),
    [error, setError] = useState(""),
    [revision, refreshUsage] = useState(0);
  const [from, to] = useMemo(
    () => windowFor(range, dates),
    [range, dates, selected, pool, revision, refresh],
  );
  const step = +to - +from <= 48 * 3600000 ? "hour" : "day";
  useEffect(() => {
    const ctrl = new AbortController(),
      params = new URLSearchParams({
        from: String(Math.floor(+from / 1000)),
        to: String(Math.ceil(+to / 1000)),
        step,
        tz: zone,
      });
    if (pool !== "all") params.set("pool", pool);
    selected.forEach((id) => params.append("account", id));
    setReport(undefined);
    setError("");
    api<Usage>("/usage?" + params, { signal: ctrl.signal })
      .then(setReport)
      .catch((e) => {
        if (!ctrl.signal.aborted) setError(e.message);
      });
    return () => ctrl.abort();
  }, [from, to, selected, pool, step]);
  const total = report?.total,
    points = report?.points.map((p) => ({
      ...p,
      label: format(p.at * 1000, step === "hour" ? "HH:mm" : "MM/dd"),
      rate: rate(p),
      cost: amount(p),
    }));
  const rows =
    report?.models
      .slice()
      .sort((a, b) => (amount(b) ?? -1) - (amount(a) ?? -1)) ?? [];
  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center gap-2.5">
        <Popover>
          <PopoverTrigger asChild>
            <Button variant="outline" className="max-w-64">
              <Users />
              <span className="truncate">
                {!selected.length
                  ? "全部账号"
                  : selected.length === 1
                    ? accounts.find((a) => a.id === selected[0])?.email ||
                      selected[0]
                    : `已选 ${selected.length} 个账号`}
              </span>
              <ChevronDown />
            </Button>
          </PopoverTrigger>
          <PopoverContent
            align="start"
            className="space-y-3 text-sm max-h-80 overflow-auto"
          >
            <label className="flex items-center gap-2">
              <Checkbox
                checked={!selected.length}
                onCheckedChange={() => select([])}
              />
              全部账号
            </label>
            {accounts.map((a) => (
              <label className="flex items-center gap-2 break-all" key={a.id}>
                <Checkbox
                  checked={selected.includes(a.id)}
                  onCheckedChange={(v) =>
                    select(
                      v
                        ? [...selected, a.id]
                        : selected.filter((id) => id !== a.id),
                    )
                  }
                />
                {accountName(a)}
              </label>
            ))}
          </PopoverContent>
        </Popover>
        <Select value={pool} onValueChange={setPool}>
          <SelectTrigger aria-label="选择额度池">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">全部额度池</SelectItem>
            <SelectItem value="Claude">Claude 池</SelectItem>
            <SelectItem value="Gemini">Gemini 池</SelectItem>
            <SelectItem value="Unknown">未归属</SelectItem>
          </SelectContent>
        </Select>
        <div className="grow" />
        <ToggleGroup
          type="single"
          variant="outline"
          value={range}
          onValueChange={(v) => v && setRange(v)}
        >
          {presets.map((v) => (
            <ToggleGroupItem
              value={v}
              key={v}
              className="text-xs sm:text-sm px-2 sm:px-3 data-[state=on]:text-primary"
            >
              {v}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        <Popover
          open={open}
          onOpenChange={(v) => {
            setOpen(v);
            if (v) setDraft(dates);
          }}
        >
          <PopoverTrigger asChild>
            <Button variant={range === "自定义" ? "secondary" : "outline"}>
              <CalendarDays />
              自定义
            </Button>
          </PopoverTrigger>
          <PopoverContent align="end" className="w-auto p-0">
            <Calendar
              mode="range"
              selected={draft}
              onSelect={setDraft}
              locale={zhCN}
              disabled={{ after: new Date() }}
              defaultMonth={draft?.from}
              resetOnSelect
            />
            <div className="px-3 pb-3">
              <Button
                className="w-full"
                disabled={!draft?.from}
                onClick={() => {
                  setDates({ from: draft!.from, to: draft!.to || draft!.from });
                  setRange("自定义");
                  setOpen(false);
                }}
              >
                应用日期范围
              </Button>
            </div>
          </PopoverContent>
        </Popover>
      </div>
      <div className="text-xs text-muted-foreground flex items-center flex-wrap gap-2">
        <CalendarDays className="size-4" />
        {format(from, "yyyy/MM/dd HH:mm")} – {format(to, "yyyy/MM/dd HH:mm")} ·{" "}
        {zone}{" "}
        <span className="ml-auto">
          {step === "hour" ? "按小时" : "按天"}统计
        </span>
      </div>
      {error ? (
        <Alert variant="destructive">
          <AlertTitle>用量查询失败</AlertTitle>
          <AlertDescription>
            {error}
            <Button
              variant="outline"
              onClick={() => refreshUsage((v) => v + 1)}
            >
              <RefreshCw />
              重试
            </Button>
          </AlertDescription>
        </Alert>
      ) : !total ? (
        <Skeleton className="h-80" />
      ) : (
        <>
          <Card className="shadow-none gap-4">
            <CardContent className="grid grid-cols-2 gap-5 sm:grid-cols-3 xl:grid-cols-5">
              {[
                ["已计费用 · USD", money(amount(total)), "text-[#79b2ff]"],
                ["缓存命中率", percent(rate(total)), "text-[#45d9b8]"],
                ["缓存读取", tokens(total.read), ""],
                ["总 Token", tokens(total.input + total.output), ""],
                ["请求次数", total.requests.toLocaleString(), ""],
              ].map(([label, value, color]) => (
                <div
                  key={label}
                  className="xl:not-first:border-l xl:not-first:pl-6"
                >
                  <div className="text-muted-foreground flex items-center gap-2 text-sm">
                    {color && <ChartSpline className={"size-4 " + color} />}
                    {label}
                  </div>
                  <p className={"text-2xl font-semibold mt-1 " + color}>
                    {value}
                  </p>
                </div>
              ))}
            </CardContent>
            <CardContent className="px-2 sm:px-5">
              {total.requests ? (
                <ChartContainer
                  config={chartConfig}
                  className="aspect-auto w-full h-64"
                >
                  <LineChart
                    accessibilityLayer
                    data={points}
                    margin={{ top: 16, left: 4, right: 5, bottom: 0 }}
                  >
                    <CartesianGrid vertical={false} strokeDasharray="4 5" />
                    <XAxis
                      dataKey="label"
                      tickLine={false}
                      axisLine={false}
                      tickMargin={9}
                      minTickGap={28}
                      interval="preserveStartEnd"
                    />
                    <YAxis
                      yAxisId="usd"
                      tickFormatter={(v) => "$" + v}
                      width={55}
                      tickLine={false}
                      axisLine={false}
                      tick={{ fill: chartConfig.cost.color }}
                    />
                    <YAxis
                      yAxisId="percent"
                      orientation="right"
                      domain={[0, 100]}
                      ticks={[0, 25, 50, 75, 100]}
                      tickFormatter={(v) => v + "%"}
                      width={43}
                      tickLine={false}
                      axisLine={false}
                      tick={{ fill: chartConfig.rate.color }}
                    />
                    <ChartTooltip
                      filterNull={false}
                      cursor={{ strokeDasharray: "4 4" }}
                      content={
                        <ChartTooltipContent
                          className="min-w-48 gap-2 p-3 bg-popover"
                          labelFormatter={(_, payload) => {
                            const p = payload[0].payload;
                            return (
                              <div className="flex justify-between gap-3 pb-2 border-b">
                                <span>
                                  {format(
                                    p.at * 1000,
                                    step === "hour"
                                      ? "MM/dd HH:mm"
                                      : "yyyy/MM/dd",
                                  )}
                                </span>
                                <span>{p.requests} 次</span>
                              </div>
                            );
                          }}
                          formatter={(_, name, item) => {
                            const p = item.payload;
                            return name === "cost" ? (
                              <span className="flex w-full justify-between text-[#79b2ff]">
                                费用<b>{money(p.cost)}</b>
                              </span>
                            ) : (
                              <div className="grid gap-2 w-full">
                                <span className="flex justify-between text-[#45d9b8]">
                                  缓存命中率<b>{percent(p.rate)}</b>
                                </span>
                                <span className="flex justify-between">
                                  缓存读取<b>{tokens(p.read)}</b>
                                </span>
                                <span className="flex justify-between">
                                  缓存写入<b>{tokens(p.write)}</b>
                                </span>
                                {p.missing > 0 && (
                                  <span className="text-amber-300">
                                    待计价 {p.missing} 次
                                  </span>
                                )}
                              </div>
                            );
                          }}
                        />
                      }
                    />
                    <Line
                      isAnimationActive={false}
                      dataKey="cost"
                      yAxisId="usd"
                      type="linear"
                      stroke="var(--color-cost)"
                      strokeWidth={2.5}
                      dot={{ r: 2.8, fill: "var(--color-card)" }}
                      activeDot={{ r: 5 }}
                    />
                    <Line
                      isAnimationActive={false}
                      dataKey="rate"
                      yAxisId="percent"
                      type="linear"
                      stroke="var(--color-rate)"
                      strokeWidth={2.5}
                      dot={{ r: 2.8, fill: "var(--color-card)" }}
                      activeDot={{ r: 5 }}
                    />
                  </LineChart>
                </ChartContainer>
              ) : (
                <div className="py-16 text-center text-muted-foreground">
                  所选时段暂无用量记录
                </div>
              )}
            </CardContent>
          </Card>
          <Card className="shadow-none gap-3">
            <CardHeader className="flex items-center gap-3">
              <CardTitle>模型用量</CardTitle>
              <Badge variant="secondary">{rows.length} 个模型</Badge>
              <div className="grow" />
              <Button variant="link" size="sm" onClick={pricing}>
                价格与重算
              </Button>
            </CardHeader>
            <Table>
              <TableHeader>
                <TableRow className="bg-muted/50">
                  {[
                    "模型",
                    "请求",
                    "普通输入",
                    "输出",
                    "缓存读取",
                    "缓存写入",
                    "缓存命中率",
                    "总 Token",
                    "费用 (USD)",
                  ].map((label, i) => (
                    <TableHead
                      className="text-right px-3 first:text-left first:pl-6 last:pr-6 last:text-primary text-xs"
                      key={label}
                      aria-sort={i === 8 ? "descending" : undefined}
                    >
                      {label}
                      {i === 8 && <ArrowDown className="inline size-3.5" />}
                    </TableHead>
                  ))}
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((r) => {
                  const Icon =
                    r.pool === "Claude"
                      ? Sun
                      : r.pool === "Gemini"
                        ? Sparkles
                        : Layers;
                  return (
                    <TableRow
                      key={r.pool + ":" + r.model}
                      className="[&>td]:text-right [&>td]:px-3 [&>td]:py-3.5"
                    >
                      <TableCell className="!pl-6 !text-left">
                        <span className="flex gap-2 items-center font-medium">
                          <Icon
                            className={
                              "size-4 " +
                              (r.pool === "Claude"
                                ? "text-orange-300"
                                : r.pool === "Gemini"
                                  ? "text-blue-400"
                                  : "text-muted-foreground")
                            }
                          />
                          {r.model}
                        </span>
                      </TableCell>
                      <TableCell>{r.requests.toLocaleString()}</TableCell>
                      <TableCell>
                        {tokens(Math.max(0, r.input - r.read - (r.write ?? 0)))}
                      </TableCell>
                      <TableCell title={"其中推理 " + tokens(r.reasoning)}>
                        {tokens(r.output)}
                      </TableCell>
                      <TableCell>{tokens(r.read)}</TableCell>
                      <TableCell>{tokens(r.write)}</TableCell>
                      <TableCell className="text-emerald-300">
                        {percent(rate(r))}
                      </TableCell>
                      <TableCell>{tokens(r.input + r.output)}</TableCell>
                      <TableCell className="font-semibold !pr-6">
                        {r.missing > 0 && (
                          <Badge
                            variant="outline"
                            className="text-amber-300 mr-1.5"
                          >
                            {r.missing} 次待计价
                          </Badge>
                        )}
                        {amount(r) != null && money(r.cost)}
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
            <CardFooter className="flex flex-wrap justify-between gap-2 pt-1 text-xs text-muted-foreground">
              <span>
                已计价 {(total.requests - total.missing).toLocaleString()} /{" "}
                {total.requests.toLocaleString()} 次请求{" "}
                {total.missing > 0 && (
                  <span className="text-amber-300"> · 缺价项仍计入用量</span>
                )}
              </span>
              <span>
                命中率 = 读取 ÷ 总输入 · — 表示无数据 · 费用为 API 等值
              </span>
            </CardFooter>
          </Card>
        </>
      )}
    </div>
  );
}
