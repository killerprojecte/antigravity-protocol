import "./index.css";
import { useState, useEffect, lazy, Suspense } from "react";
import { createRoot } from "react-dom/client";
import { Triangle, RefreshCw } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Separator } from "@/components/ui/separator";
import { TooltipProvider } from "@/components/ui/tooltip";
import { Spinner } from "@/components/ui/spinner";
import {
  SidebarInset,
  SidebarProvider,
  SidebarTrigger,
} from "@/components/ui/sidebar";
import { Toaster } from "@/components/ui/sonner";
import { LoginForm } from "@/components/login-form";
import { AppSidebar, pages } from "@/components/app-sidebar";
import { api, report, type Session, type Account } from "@/api";
const Accounts = lazy(() => import("@/Accounts"));
const UsagePage = lazy(() => import("@/Usage"));
const Pricing = lazy(() => import("@/Pricing"));
const Gateway = lazy(() => import("@/Gateway"));

function Console({
  session,
  onLogout,
}: {
  session: Session;
  onLogout: () => void;
}) {
  const [status, setStatus] = useState<{
      route: string;
      protocol_version: string;
    }>(),
    [accounts, setAccounts] = useState<Account[]>(),
    [selection, select] = useState<string[]>([]),
    [refresh, update] = useState(0);
  const current = () =>
    pages.find((p) => "#" + p.id === location.hash) ?? pages[0];
  const [page, setPage] = useState(current);
  useEffect(() => {
    const change = () => {
      setPage(current());
      window.scrollTo(0, 0);
    };
    window.addEventListener("hashchange", change);
    return () => window.removeEventListener("hashchange", change);
  }, []);
  function navigate(id: string) {
    location.hash = id;
  }
  useEffect(() => {
    const ctrl = new AbortController(),
      options = { signal: ctrl.signal };
    api<{ route: string; protocol_version: string }>("/status", options)
      .then(setStatus)
      .catch(report);
    api<{ accounts: Account[] }>("/accounts", options)
      .then((x) => {
        setAccounts(x.accounts ?? []);
      })
      .catch((e) => {
        if (!ctrl.signal.aborted) {
          setAccounts([]);
          report(e);
        }
      });
    return () => ctrl.abort();
  }, [refresh]);
  const reload = () => update((v) => v + 1);
  return (
    <SidebarProvider
      style={{ "--sidebar-width": "14rem" } as React.CSSProperties}
    >
      <AppSidebar
        page={page.id}
        onSelect={navigate}
        version={status?.protocol_version}
        local={session.local}
        logout={() =>
          api("/session", { method: "DELETE" }).then(onLogout).catch(report)
        }
      />
      <SidebarInset className="min-w-0">
        <header className="flex gap-3 items-center h-16 border-b px-4 lg:px-7">
          <SidebarTrigger aria-label="切换导航" />
          <Separator orientation="vertical" className="!h-5" />
          <h1 className="text-lg font-semibold tracking-tight">{page.title}</h1>
          <div className="grow" />
          {status && (
            <Badge variant="outline" className="gap-2">
              <span className="size-1.5 rounded-full bg-emerald-400" />
              {status.route.toUpperCase()}
            </Badge>
          )}
          <Button
            size="icon"
            variant="ghost"
            aria-label="刷新页面数据"
            onClick={reload}
          >
            <RefreshCw />
          </Button>
        </header>
        <div className="mx-auto w-full max-w-[1650px] min-w-0 p-4 lg:p-7">
          <Suspense fallback={<Spinner />}>
            {page.id === "accounts" &&
              (accounts ? (
                <Accounts
                  accounts={accounts}
                  reload={reload}
                  analyze={(ids) => {
                    select(ids);
                    navigate("usage");
                  }}
                />
              ) : (
                <Spinner />
              ))}
            {page.id === "usage" && (
              <UsagePage
                accounts={accounts ?? []}
                selected={selection}
                select={select}
                refresh={refresh}
                pricing={() => navigate("pricing")}
              />
            )}
            {page.id === "pricing" && <Pricing key={refresh} />}
            {page.id === "gateway" && <Gateway key={refresh} />}
          </Suspense>
        </div>
      </SidebarInset>
    </SidebarProvider>
  );
}
function App() {
  const [session, setSession] = useState<Session>();
  useEffect(() => {
    const logout = () => setSession({ authenticated: false, local: false });
    window.addEventListener("session-expired", logout);
    api<Session>("/session")
      .then(setSession)
      .catch((e) => {
        report(e);
        logout();
      });
    return () => window.removeEventListener("session-expired", logout);
  }, []);
  return (
    <TooltipProvider>
      <Toaster theme="dark" richColors />
      {session?.authenticated ? (
        <Console
          session={session}
          onLogout={() => {
            location.hash = "";
            setSession({ authenticated: false, local: false });
          }}
        />
      ) : (
        <main className="flex min-h-svh flex-col items-center justify-center gap-7 p-6 bg-radial-[at_50%_25%] from-slate-800/60 to-background to-70%">
          <div className="flex items-center gap-3 text-xl tracking-tight font-semibold">
            <Triangle
              strokeWidth={3}
              className="size-8 text-primary fill-primary/15"
            />
            Antigravity Protocol
          </div>
          {session ? (
            <LoginForm className="w-full max-w-sm" onLogin={setSession} />
          ) : (
            <Spinner />
          )}
        </main>
      )}
    </TooltipProvider>
  );
}
createRoot(document.getElementById("root")!).render(<App />);
