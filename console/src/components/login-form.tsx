import { cn } from "cn";
import { useState } from "react";
import { ArrowRight, ShieldCheck } from "lucide-react";
import { api, type Session } from "@/api";
import { Spinner } from "@/components/ui/spinner";

import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import {
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field";
import { Input } from "@/components/ui/input";

export function LoginForm({
  onLogin,
  className,
}: {
  onLogin: (s: Session) => void;
  className?: string;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  return (
    <div className={cn("flex flex-col gap-6", className)}>
      <Card>
        <CardHeader>
          <CardTitle className="text-xl">登录管理控制台</CardTitle>
          <CardDescription className="break-all">
            {location.host}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              if (busy) return;
              const key = String(
                new FormData(e.currentTarget).get("key"),
              ).trim();
              setBusy(true);
              setError("");
              try {
                const session = await api<Session>("/session", {
                  method: "POST",
                  headers: { Authorization: `Bearer ${key}` },
                });
                if (session.authenticated) onLogin(session);
                else setError("登录失败，请检查控制密钥。");
              } catch {
                setError("无法登录，请检查网关连接和控制密钥。");
              } finally {
                setBusy(false);
              }
            }}
          >
            <FieldGroup>
              <Field>
                <FieldLabel htmlFor="key">控制密钥</FieldLabel>
                <Input
                  id="key"
                  name="key"
                  type="password"
                  autoComplete="current-password"
                  required
                  placeholder="输入网关 API 密钥"
                  aria-invalid={!!error}
                />
                {error && (
                  <FieldDescription role="alert" className="text-destructive">
                    {error}
                  </FieldDescription>
                )}
              </Field>
              <Field>
                <Button type="submit" disabled={busy}>
                  {busy ? <Spinner /> : <ArrowRight />}登录控制台
                </Button>
                <FieldDescription className="flex gap-2 items-center justify-center text-xs">
                  <ShieldCheck className="size-4" />
                  此设备保持登录 7 天，可随时退出
                </FieldDescription>
              </Field>
            </FieldGroup>
          </form>
        </CardContent>
      </Card>
    </div>
  );
}
