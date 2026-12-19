import {
  Activity,
  UsersRound,
  ChartSpline,
  Coins,
  SlidersHorizontal,
  LogOut,
  Triangle,
  LockKeyhole,
} from "lucide-react";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarHeader,
  SidebarRail,
  SidebarGroup,
  SidebarGroupLabel,
  SidebarGroupContent,
  SidebarMenu,
  SidebarMenuItem,
  SidebarMenuButton,
  useSidebar,
} from "@/components/ui/sidebar";
import { Separator } from "@/components/ui/separator";
import { Button } from "@/components/ui/button";
export const pages = [
  { title: "账号与额度", icon: UsersRound, id: "accounts" },
  { title: "用量分析", icon: ChartSpline, id: "usage" },
  { title: "价格与重算", icon: Coins, id: "pricing" },
  { title: "网关与追踪", icon: SlidersHorizontal, id: "gateway" },
];
export function AppSidebar({
  page,
  onSelect,
  logout,
  local,
  version,
}: {
  page: string;
  onSelect: (id: string) => void;
  logout: () => void;
  local: boolean;
  version?: string;
}) {
  const { setOpenMobile } = useSidebar();
  return (
    <Sidebar>
      <SidebarHeader className="p-5">
        <div className="flex gap-3 items-center">
          <Triangle
            className="size-8 text-primary fill-primary/15"
            strokeWidth={3}
          />
          <div>
            <strong className="text-lg tracking-tight">Antigravity</strong>
            <p className="text-xs text-muted-foreground tracking-widest">
              PROTOCOL
            </p>
          </div>
        </div>
      </SidebarHeader>
      <SidebarContent>
        <SidebarGroup className="px-3">
          <SidebarGroupLabel>管理控制台</SidebarGroupLabel>
          <SidebarGroupContent>
            <SidebarMenu className="gap-1.5">
              {pages.map((p) => (
                <SidebarMenuItem key={p.id}>
                  <SidebarMenuButton
                    isActive={page === p.id}
                    onClick={() => {
                      onSelect(p.id);
                      setOpenMobile(false);
                    }}
                    className="h-10 px-3 gap-3"
                  >
                    <p.icon />
                    {p.title}
                  </SidebarMenuButton>
                </SidebarMenuItem>
              ))}
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>
      </SidebarContent>
      <SidebarFooter className="p-4 gap-4">
        <div className="space-y-1 text-xs text-muted-foreground px-1">
          <p className="flex items-center gap-2 text-foreground">
            <Activity
              className={version ? "size-4 text-emerald-400" : "size-4"}
            />
            {version ? "CLI " + version : "正在连接"}
          </p>
          <p className="truncate">{location.host}</p>
        </div>
        <Separator />
        {local ? (
          <span className="flex items-center gap-2 text-sm">
            <LockKeyhole className="size-4" />
            本机免密访问
          </span>
        ) : (
          <Button variant="ghost" className="justify-start" onClick={logout}>
            <LogOut />
            退出登录
          </Button>
        )}
      </SidebarFooter>
      <SidebarRail />
    </Sidebar>
  );
}
