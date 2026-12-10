"use client";

import * as React from "react";

import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { api } from "@/lib/api";
import type { SkillGitSourceStatus } from "@/lib/types";

export function SkillGitCard() {
  const [status, setStatus] = React.useState<SkillGitSourceStatus | null>(null);
  const [error, setError] = React.useState("");
  const [starting, setStarting] = React.useState(false);

  React.useEffect(() => {
    let active = true;
    const refresh = async () => {
      try {
        const value = await api.skillGitSource();
        if (active) {
          setStatus(value);
          setError("");
        }
      } catch (e) {
        if (active) setError((e as Error).message);
      }
    };
    void refresh();
    const timer = setInterval(() => {
      void refresh();
    }, 5000);
    return () => {
      active = false;
      clearInterval(timer);
    };
  }, []);

  const sync = async () => {
    setStarting(true);
    try {
      setStatus(await api.syncSkillGitSource());
      toast.success("已开始同步 Skill 仓库");
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setStarting(false);
    }
  };

  return (
    <Card>
      <CardHeader>
        <CardTitle>Skill Git 同步</CardTitle>
        <CardDescription>
          在 config.json 的 skill_git_source 中配置仓库、分支和同步周期。保存配置后自动读取，无需重启。
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3 text-sm">
        {error && (
          <p role="alert" className="text-destructive">
            {error}
          </p>
        )}
        {status && (
          <>
            {status.config_error && (
              <p role="alert" className="text-destructive">
                {status.config_error}
              </p>
            )}
            <p className="break-all">仓库：{status.config.url || "未配置"}</p>
            <p>
              分支：{status.config.branch || "—"} · 自动同步：
              {status.config.enabled ? `每 ${status.config.interval_seconds} 秒` : "关闭"}
            </p>
            <p>
              当前版本：<code>{status.current?.commit || "使用本地技能"}</code>
            </p>
            <p>
              Bot 推送：
              {status.config.push_enabled ? `允许更新 ${status.config.branch}（冲突时停止并保留草稿）` : "关闭"}
            </p>
            {status.current &&
              (status.current.url !== status.config.url || status.current.branch !== status.config.branch) && (
                <p className="break-all text-muted-foreground">
                  仍在使用上次成功同步的来源：{status.current.url}（{status.current.branch}）
                </p>
              )}
            <p>最近检查成功：{status.last_success ? new Date(status.last_success).toLocaleString() : "暂无"}</p>
            {status.last_error && (
              <p role="alert" className="text-destructive">
                {status.last_error}。当前技能版本保持不变。
              </p>
            )}
            <p className="text-muted-foreground">
              技能内容由 Git 仓库维护；启用 Bot 推送后可通过工具提交修改。Agent 可见性仍在技能页设置，运行中的 Agent
              继续使用已加载的版本。
            </p>
            <Button
              onClick={() => {
                void sync();
              }}
              disabled={starting || status.running || !status.config.url || !!status.config_error}
            >
              {starting || status.running ? "同步中…" : "立即同步"}
            </Button>
          </>
        )}
      </CardContent>
    </Card>
  );
}
