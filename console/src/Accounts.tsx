import { useState, useEffect, useRef } from "react";
import { format, formatDistanceStrict } from "date-fns";
import { zhCN } from "date-fns/locale";
import { toast } from "sonner";
import {
  Plus,
  RefreshCw,
  Ellipsis,
  ChartNoAxesCombined,
  Trash2,
  Star,
  Boxes,
  ChevronLeft,
  ChevronRight,
  ExternalLink,
  Info,
  Sun,
  Sparkles,
  Search,
  Layers,
  Users,
  UserRoundCheck,
  ShieldAlert,
} from "lucide-react";
import {
  api,
  report,
  accountName,
  money,
  tokens,
  type Account,
  type Quota,
} from "@/api";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
  CardDescription,
  CardFooter,
} from "@/components/ui/card";
import { Avatar, AvatarFallback } from "@/components/ui/avatar";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Field, FieldLabel, FieldDescription } from "@/components/ui/field";
import { Switch } from "@/components/ui/switch";
import { Progress } from "@/components/ui/progress";
import { Skeleton } from "@/components/ui/skeleton";
import { Checkbox } from "@/components/ui/checkbox";
import { Spinner } from "@/components/ui/spinner";
import { Alert, AlertTitle, AlertDescription } from "@/components/ui/alert";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
  DropdownMenuSeparator,
} from "@/components/ui/dropdown-menu";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogFooter,
  DialogTitle,
  DialogDescription,
} from "@/components/ui/dialog";
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
  SheetDescription,
} from "@/components/ui/sheet";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import {
  Pagination,
  PaginationItem,
  PaginationContent,
} from "@/components/ui/pagination";
import {
  Select,
  SelectTrigger,
  SelectValue,
  SelectContent,
  SelectItem,
} from "@/components/ui/select";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";

type Login = { login_id: string; authorization_url: string };
type Model = {
  id: string;
  name?: string;
  max_input_tokens?: number;
  max_output_tokens?: number;
};
function reset(s: string | undefined, now: number) {
  if (!s) return "无重置时间";
  const t = Date.parse(s);
  if (!Number.isFinite(t)) return s;
  if (t <= now) return "待刷新";
  return formatDistanceStrict(t, now, { locale: zhCN }) + "后";
}
function quotaDetails(q?: Quota) {
  const seen = new Set<string>();
  return q?.groups
    ?.map((group) => ({
      ...group,
      buckets: group.buckets?.flatMap((bucket) => {
        const window = bucket.window?.trim().toLowerCase();
        if (
          ![
            "1w",
            "weekly",
            "week",
            "1 week",
            "7 days",
            "7 day",
            "7d",
            "168h",
          ].includes(window)
        )
          return [bucket];
        const key = JSON.stringify([group.display_name, bucket.id]);
        if (bucket.id && seen.has(key)) return [];
        seen.add(key);
        return [{ ...bucket, window: "7d" }];
      }),
    }))
    .filter((g) => g.buckets?.length || g.description);
}
const colors = [
  "bg-indigo-400/15 text-indigo-200",
  "bg-teal-400/15 text-teal-200",
  "bg-sky-400/15 text-sky-200",
  "bg-orange-400/15 text-orange-200",
  "bg-pink-400/15 text-pink-200",
];
export default function Accounts({
  accounts,
  reload,
  analyze,
}: {
  accounts: Account[];
  reload: () => void;
  analyze: (ids: string[]) => void;
}) {
  const [quotas, setQuotas] = useState<Record<string, Quota>>({}),
    [loading, setLoading] = useState<string[]>([]),
    [now, setNow] = useState(Date.now);
  const [search, setSearch] = useState(""),
    [filter, setFilter] = useState("all"),
    [page, setPage] = useState(0),
    [selected, setSelected] = useState<string[]>([]);
  const [remove, setRemove] = useState<Account>(),
    [details, setDetails] = useState<Account>(),
    [catalog, setCatalog] = useState<Account>(),
    [models, setModels] = useState<Model[]>(),
    [catalogError, setCatalogError] = useState("");
  const [open, setOpen] = useState(false),
    [login, setLogin] = useState<Login>(),
    [busy, setBusy] = useState(false),
    [unified, setUnified] = useState(false),
    [makeDefault, setDefault] = useState(false),
    [callback, setCallback] = useState("");
  const controller = useRef<AbortController | null>(null);
  async function load(force = false, ids = accounts.map((a) => a.id)) {
    if (!ids.length) return;
    controller.current?.abort();
    const c = new AbortController();
    controller.current = c;
    setLoading(ids);
    const params = new URLSearchParams();
    if (ids.length !== accounts.length)
      ids.forEach((id) => params.append("account", id));
    try {
      const q = await api<{ accounts: Quota[] }>(
        (force ? "/quotas/refresh" : "/quotas") +
          (params.size ? "?" + params : ""),
        { method: force ? "POST" : "GET", signal: c.signal },
      );
      if (!c.signal.aborted)
        setQuotas((prev) => ({
          ...prev,
          ...Object.fromEntries(
            (q.accounts ?? []).map((a) => [a.account_id, a]),
          ),
        }));
    } catch (e) {
      if (!c.signal.aborted) {
        report(e);
        setQuotas((prev) => ({
          ...prev,
          ...Object.fromEntries(
            ids.map((id) => [
              id,
              {
                ...prev[id],
                account_id: id,
                stale: !!prev[id]?.fetched_at,
                error: "无法刷新额度",
              },
            ]),
          ),
        }));
      }
    } finally {
      if (!c.signal.aborted) setLoading([]);
    }
  }
  useEffect(() => {
    setSelected((x) => x.filter((id) => accounts.some((a) => a.id === id)));
    load();
    const timer = setInterval(() => {
      if (!document.hidden && !controller.current?.signal.aborted) load();
    }, 300000);
    return () => {
      clearInterval(timer);
      controller.current?.abort();
    };
  }, [accounts]);
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), 30000);
    return () => clearInterval(id);
  }, []);
  useEffect(() => {
    if (!catalog) return;
    const controller = new AbortController();
    setModels(undefined);
    setCatalogError("");
    api<{ models: Model[] }>("/models", {
      headers: { "X-Agp-Account": catalog.id },
      signal: controller.signal,
    })
      .then((res) => setModels(res.models ?? []))
      .catch((err) => {
        if (!controller.signal.aborted) setCatalogError(err.message);
      });
    return () => controller.abort();
  }, [catalog]);
  const ok = accounts.filter((a) => quotas[a.id] && !quotas[a.id].error).length,
    failed = accounts.filter((a) => quotas[a.id]?.error).length;
  const result = accounts.filter(
    (a) =>
      [accountName(a), a.id].some((s) =>
        s.toLowerCase().includes(search.trim().toLowerCase()),
      ) &&
      (filter === "all" ||
        (filter === "default"
          ? a.default
          : filter === "error"
            ? !!quotas[a.id]?.error
            : !!quotas[a.id] && !quotas[a.id].error)),
  );
  const pages = Math.max(1, Math.ceil(result.length / 9)),
    current = Math.min(page, pages - 1),
    visible = result.slice(current * 9, current * 9 + 9);
  const toggle = (ids: string[], on: boolean) =>
    setSelected((prev) =>
      on
        ? [...new Set([...prev, ...ids])]
        : prev.filter((id) => !ids.includes(id)),
    );
  async function mutate(id: string, remove = false) {
    if (busy) return;
    setBusy(true);
    try {
      await api(
        "/accounts/" + encodeURIComponent(id) + (remove ? "" : "/default"),
        { method: remove ? "DELETE" : "POST" },
      );
      reload();
      toast.success(remove ? "账号已移除" : "默认账号已更新");
    } catch (e) {
      report(e);
    } finally {
      setBusy(false);
    }
  }
  function closeLogin() {
    if (login)
      api("/login/" + login.login_id, { method: "DELETE" }).catch(report);
    setLogin(undefined);
    setOpen(false);
    setCallback("");
  }
  async function authorize() {
    setBusy(true);
    try {
      if (!login) {
        setLogin(
          await api<Login>("/login", {
            method: "POST",
            body: JSON.stringify({ unified, make_default: makeDefault }),
          }),
        );
        return;
      }
      await api("/login/" + login.login_id + "/complete", {
        method: "POST",
        body: JSON.stringify({ callback: callback.trim() }),
      });
      setLogin(undefined);
      setOpen(false);
      setCallback("");
      reload();
      toast.success("Google 账号已连接");
    } catch (e) {
      report(e);
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center gap-3">
        <div className="grow">
          <h2 className="text-2xl font-semibold">账号总览</h2>
          <p className="mt-1 text-sm text-muted-foreground">
            百分比为上游当前用量，美元金额为本周期模型调用的 API 等值。
          </p>
        </div>
        <Button
          variant="outline"
          disabled={!!loading.length || !accounts.length}
          onClick={() => load(true)}
        >
          {loading.length ? <Spinner /> : <RefreshCw />}刷新全部额度
        </Button>
        <Button
          onClick={() => {
            setDefault(!accounts.length);
            setOpen(true);
          }}
        >
          <Plus />
          添加账号
        </Button>
      </div>
      <div className="flex items-center flex-wrap gap-2.5">
        <div className="relative grow max-w-md">
          <Search className="absolute left-3 top-2.5 size-4 text-muted-foreground" />
          <Input
            className="pl-9"
            aria-label="搜索账号"
            placeholder="搜索邮箱或账号 ID"
            value={search}
            onChange={(e) => {
              setSearch(e.target.value);
              setPage(0);
            }}
          />
        </div>
        <Select
          value={filter}
          onValueChange={(v) => {
            setFilter(v);
            setPage(0);
          }}
        >
          <SelectTrigger aria-label="账号状态">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">全部状态</SelectItem>
            <SelectItem value="ok">已同步</SelectItem>
            <SelectItem value="error">同步异常</SelectItem>
            <SelectItem value="default">默认账号</SelectItem>
          </SelectContent>
        </Select>
        <div className="grow" />
        <div className="flex items-center gap-4 text-sm text-muted-foreground">
          {(
            [
              [Users, "账号", accounts.length, ""],
              [UserRoundCheck, "已同步", ok, "text-emerald-400"],
              [ShieldAlert, "异常", failed, failed ? "text-amber-300" : ""],
            ] as const
          ).map(([I, name, n, color]) => (
            <span key={name} className="flex gap-1.5 items-center">
              <I className={"size-4 " + color} />
              {name} <b className="text-foreground">{n}</b>
            </span>
          ))}
        </div>
      </div>
      {visible.length > 0 && (
        <div className="flex flex-wrap items-center gap-3 text-xs text-muted-foreground min-h-8">
          <label className="inline-flex items-center gap-2">
            <Checkbox
              checked={
                visible.every((a) => selected.includes(a.id))
                  ? true
                  : visible.some((a) => selected.includes(a.id))
                    ? "indeterminate"
                    : false
              }
              onCheckedChange={(v) =>
                toggle(
                  visible.map((a) => a.id),
                  !!v,
                )
              }
            />
            选择本页
          </label>
          {selected.length > 0 ? (
            <>
              <span>已选 {selected.length} 个</span>
              <Button
                size="sm"
                variant="outline"
                disabled={!!loading.length}
                onClick={() => load(true, selected)}
              >
                刷新所选
              </Button>
              <Button
                size="sm"
                variant="secondary"
                onClick={() => analyze(selected)}
              >
                分析所选
              </Button>
              <Button size="sm" variant="ghost" onClick={() => setSelected([])}>
                清空
              </Button>
            </>
          ) : (
            <span>共 {result.length} 个账号</span>
          )}
          <div className="grow" />
          <Tooltip>
            <TooltipTrigger asChild>
              <Button variant="ghost" size="sm">
                <Info />
                估算说明
              </Button>
            </TooltipTrigger>
            <TooltipContent className="max-w-sm">
              累计金额统计周期开始至上次同步的已计价调用，周期内补充额度不会清零。
              总额按同一账号、模型池和额度桶的用量变化估算，包含补充的额度。不同周期不可相加。
            </TooltipContent>
          </Tooltip>
        </div>
      )}
      {!visible.length && (
        <Card>
          <CardContent className="py-10 text-center text-sm text-muted-foreground">
            {accounts.length
              ? "没有匹配的账号，请调整筛选。"
              : "暂无 Google 账号，请点击「添加账号」完成授权。"}
          </CardContent>
        </Card>
      )}
      <div className="grid grid-cols-1 gap-4 min-[1010px]:grid-cols-2 min-[1450px]:grid-cols-3">
        {visible.map((a, index) => {
          const q = quotas[a.id],
            windows = q?.windows ?? [],
            pools = Array.from(new Set(windows.map((w) => w.pool))).sort(),
            name = accountName(a);
          return (
            <Card
              key={a.id}
              className="gap-4 py-4 min-w-0 shadow-none hover:border-slate-600"
            >
              <CardHeader className="px-4 flex items-center gap-2.5">
                <Checkbox
                  aria-label={"选择 " + name}
                  checked={selected.includes(a.id)}
                  onCheckedChange={(v) => toggle([a.id], !!v)}
                />
                <Avatar className="size-9">
                  <AvatarFallback
                    className={
                      colors[index % colors.length] + " text-sm font-semibold"
                    }
                  >
                    {name.slice(0, 2).toUpperCase()}
                  </AvatarFallback>
                </Avatar>
                <div className="grow min-w-0 space-y-1">
                  <CardTitle title={name} className="truncate text-sm">
                    {name}
                  </CardTitle>
                  <CardDescription className="flex items-center gap-1.5 text-xs truncate">
                    {a.default && (
                      <Badge
                        className="h-4 px-1 text-[10px]"
                        variant="secondary"
                      >
                        默认
                      </Badge>
                    )}
                    {a.user_tier || a.entitlement_user_tier || a.track}
                    {a.unified ? " · Unified" : ""}
                  </CardDescription>
                </div>
                <Button
                  size="icon-sm"
                  variant="ghost"
                  aria-label={"刷新 " + name}
                  disabled={!!loading.length}
                  onClick={() => load(true, [a.id])}
                >
                  {loading.includes(a.id) ? <Spinner /> : <RefreshCw />}
                </Button>
                <DropdownMenu>
                  <DropdownMenuTrigger asChild>
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      aria-label={"管理 " + name}
                    >
                      <Ellipsis />
                    </Button>
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end">
                    <DropdownMenuItem onSelect={() => setCatalog(a)}>
                      <Boxes />
                      模型目录
                    </DropdownMenuItem>
                    <DropdownMenuItem onSelect={() => setDetails(a)}>
                      <Info />
                      额度详情
                    </DropdownMenuItem>
                    <DropdownMenuItem
                      disabled={a.default || busy}
                      onSelect={() => mutate(a.id)}
                    >
                      <Star />
                      设为默认
                    </DropdownMenuItem>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      variant="destructive"
                      disabled={busy}
                      onSelect={() => setRemove(a)}
                    >
                      <Trash2 />
                      移除账号
                    </DropdownMenuItem>
                  </DropdownMenuContent>
                </DropdownMenu>
              </CardHeader>
              <CardContent className="grid gap-3 px-4">
                {q?.error && (
                  <Alert variant="destructive">
                    <ShieldAlert />
                    <AlertTitle>
                      额度同步失败{q.stale ? "，显示上次快照" : ""}
                    </AlertTitle>
                    <AlertDescription className="break-all">
                      {q.error}
                    </AlertDescription>
                  </Alert>
                )}
                {!q ? (
                  <Skeleton className="h-40" />
                ) : !windows.length ? (
                  q.error ? null : (
                    <Button variant="outline" onClick={() => setDetails(a)}>
                      {q.description || "查看上游额度详情"}
                    </Button>
                  )
                ) : (
                  pools.map((pool) => {
                    const claude = pool === "Claude",
                      gemini = pool === "Gemini",
                      Icon = claude ? Sun : gemini ? Sparkles : Layers;
                    return (
                      <section className="border-t pt-3 space-y-2" key={pool}>
                        <div className="flex items-center text-xs gap-1.5">
                          <Icon
                            className={
                              "size-4 " +
                              (claude
                                ? "text-orange-300"
                                : gemini
                                  ? "text-blue-400"
                                  : "text-muted-foreground")
                            }
                          />
                          <strong>
                            {pool === "Unknown" ? "未归属" : pool + " 池"}
                          </strong>
                          <span className="ml-auto text-muted-foreground">
                            周期累计 / 预估总额
                          </span>
                        </div>
                        {windows
                          .filter((w) => w.pool === pool)
                          .map((w, i) => {
                            const p = w.used_percent;
                            return (
                              <Tooltip key={w.bucket_id + ":" + w.window + i}>
                                <TooltipTrigger asChild>
                                  <div
                                    tabIndex={0}
                                    className="grid grid-cols-[2rem_minmax(2rem,1fr)_3.6rem_auto] text-xs items-center gap-x-2 gap-y-1"
                                  >
                                    <span className="truncate font-semibold">
                                      {w.window || "—"}
                                    </span>
                                    {p != null && !w.disabled ? (
                                      <Progress
                                        aria-label={`${pool} ${w.window} 已用`}
                                        value={p}
                                        className={
                                          "h-1.5 bg-slate-700/70 " +
                                          (claude
                                            ? "[&>div]:bg-orange-300"
                                            : gemini
                                              ? "[&>div]:bg-blue-400"
                                              : "[&>div]:bg-slate-400")
                                        }
                                      />
                                    ) : (
                                      <span />
                                    )}
                                    <span className="text-right">
                                      {w.disabled
                                        ? "停用"
                                        : p == null
                                          ? "—"
                                          : p.toFixed(1) + "%"}
                                    </span>
                                    <span className="text-right min-w-24">
                                      {w.disabled ? (
                                        "—"
                                      ) : w.remaining_amount != null ? (
                                        "剩余 " + w.remaining_amount
                                      ) : w.used_usd == null &&
                                        w.limit_usd == null ? (
                                        <>
                                          {w.tokens != null
                                            ? tokens(w.tokens) + " Token · "
                                            : ""}
                                          待估
                                        </>
                                      ) : (
                                        <>
                                          {money(w.used_usd)}
                                          <span className="text-muted-foreground">
                                            {" "}
                                            / {w.estimated ? "≈ " : ""}
                                            {money(w.limit_usd)}
                                          </span>
                                        </>
                                      )}
                                    </span>
                                    <span className="col-start-2 col-span-3 text-[11px] text-muted-foreground">
                                      {!!w.missing && !w.disabled && (
                                        <span className="mr-2 text-amber-500">
                                          {w.missing} 次待计价
                                        </span>
                                      )}
                                      {w.reset_time &&
                                      Date.parse(w.reset_time) > now
                                        ? reset(w.reset_time, now) + "重置"
                                        : reset(w.reset_time, now)}
                                    </span>
                                  </div>
                                </TooltipTrigger>
                                <TooltipContent>
                                  {w.display_name || w.bucket_id} ·{" "}
                                  {tokens(w.tokens)} Token
                                  <br />
                                  {w.reset_time &&
                                    new Date(w.reset_time).toLocaleString()}
                                </TooltipContent>
                              </Tooltip>
                            );
                          })}
                      </section>
                    );
                  })
                )}
              </CardContent>
              <CardFooter className="mt-auto px-4 border-t !pt-3 gap-2">
                <Button
                  className="text-muted-foreground px-0 text-xs"
                  variant="link"
                  size="sm"
                  onClick={() => setDetails(a)}
                >
                  {q?.fetched_at
                    ? format(new Date(q.fetched_at), "MM/dd HH:mm") + " 同步"
                    : "额度详情"}
                </Button>
                <div className="grow" />
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => analyze([a.id])}
                >
                  <ChartNoAxesCombined />
                  查看用量
                </Button>
              </CardFooter>
            </Card>
          );
        })}
      </div>
      {pages > 1 && (
        <Pagination>
          <PaginationContent>
            <PaginationItem>
              <Button
                aria-label="上一页"
                size="icon"
                variant="outline"
                disabled={current === 0}
                onClick={() => setPage(current - 1)}
              >
                <ChevronLeft />
              </Button>
            </PaginationItem>
            <PaginationItem className="px-4 text-sm">
              {current + 1} / {pages}
            </PaginationItem>
            <PaginationItem>
              <Button
                aria-label="下一页"
                size="icon"
                variant="outline"
                disabled={current + 1 === pages}
                onClick={() => setPage(current + 1)}
              >
                <ChevronRight />
              </Button>
            </PaginationItem>
          </PaginationContent>
        </Pagination>
      )}
      <Dialog
        open={open}
        onOpenChange={(v) => {
          if (!v && !busy) closeLogin();
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>添加 Google 账号</DialogTitle>
            <DialogDescription>
              通过 Google 授权连接网关，账号授权与控制台登录相互独立。
            </DialogDescription>
          </DialogHeader>
          {login ? (
            <>
              <Button variant="outline" asChild>
                <a
                  href={login.authorization_url}
                  rel="noreferrer"
                  target="_blank"
                >
                  <ExternalLink />
                  打开授权页面
                </a>
              </Button>
              <Field>
                <FieldLabel htmlFor="callback">回调地址或授权码</FieldLabel>
                <Textarea
                  id="callback"
                  autoComplete="off"
                  value={callback}
                  onChange={(e) => setCallback(e.target.value)}
                />
                <FieldDescription>
                  在新窗口完成登录后，粘贴跳转后的完整地址或授权码。
                </FieldDescription>
              </Field>
            </>
          ) : (
            <>
              <Field orientation="horizontal">
                <FieldLabel htmlFor="unified">统一登录</FieldLabel>
                <Switch
                  id="unified"
                  checked={unified}
                  onCheckedChange={setUnified}
                />
              </Field>
              <Field orientation="horizontal">
                <FieldLabel htmlFor="default">设为默认账号</FieldLabel>
                <Switch
                  id="default"
                  checked={makeDefault}
                  onCheckedChange={setDefault}
                />
              </Field>
            </>
          )}
          <DialogFooter>
            <Button variant="outline" onClick={closeLogin} disabled={busy}>
              取消
            </Button>
            <Button
              onClick={authorize}
              disabled={busy || (!!login && !callback.trim())}
            >
              {busy && <Spinner />}
              {login ? "完成授权" : "开始授权"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <AlertDialog
        open={!!remove}
        onOpenChange={(v) => {
          if (!v) setRemove(undefined);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>移除账号？</AlertDialogTitle>
            <AlertDialogDescription>
              {remove && accountName(remove)}{" "}
              的进行中请求会被取消。继续使用需要重新授权。
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>取消</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => remove && mutate(remove.id, true)}
            >
              确认移除
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      <Sheet
        open={!!details || !!catalog}
        onOpenChange={(v) => {
          if (!v) {
            setDetails(undefined);
            setCatalog(undefined);
          }
        }}
      >
        <SheetContent className="overflow-auto">
          <SheetHeader>
            <SheetTitle>{details ? "额度详情" : "模型目录"}</SheetTitle>
            <SheetDescription className="break-all">
              {details ? accountName(details) : catalog && accountName(catalog)}
            </SheetDescription>
          </SheetHeader>
          <div className="space-y-3 px-4 pb-6 text-sm break-words">
            {catalog &&
              (catalogError ||
                (!models ? (
                  <Spinner />
                ) : models.length === 0 ? (
                  "暂无模型"
                ) : (
                  models.map((m) => (
                    <Card key={m.id} className="p-4 gap-1">
                      <CardTitle>{m.name || m.id}</CardTitle>
                      <code className="break-all text-xs text-primary">
                        {m.id}
                      </code>
                      <CardDescription>
                        上下文 {tokens(m.max_input_tokens)} · 最大输出{" "}
                        {tokens(m.max_output_tokens)}
                      </CardDescription>
                    </Card>
                  ))
                )))}
            {details && (
              <>
                <p>
                  {quotas[details.id]?.error ||
                    quotas[details.id]?.description ||
                    "上游额度窗口"}
                </p>
                {quotaDetails(quotas[details.id])?.map((g, i) => (
                  <Card key={i} className="p-4 gap-2">
                    <CardTitle>{g.display_name}</CardTitle>
                    <CardDescription>{g.description}</CardDescription>
                    {g.buckets?.map((w, j) => (
                      <div className="space-y-1 border-t pt-3" key={j}>
                        <p>
                          {w.display_name || w.id} · {w.window}
                        </p>
                        <p>
                          {w.disabled
                            ? "停用"
                            : w.remaining_percent != null
                              ? "剩余 " + w.remaining_percent.toFixed(2) + "%"
                              : w.remaining_amount != null
                                ? "剩余 " + w.remaining_amount
                                : "暂无额度数据"}
                        </p>
                        <p className="text-xs text-muted-foreground">
                          {w.description}{" "}
                          {w.reset_time &&
                            new Date(w.reset_time).toLocaleString()}
                        </p>
                      </div>
                    ))}
                  </Card>
                ))}
              </>
            )}
          </div>
        </SheetContent>
      </Sheet>
    </div>
  );
}
