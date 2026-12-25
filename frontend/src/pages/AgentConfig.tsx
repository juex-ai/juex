import { useCallback, useEffect, useState } from "react";
import { RefreshCw, Save } from "lucide-react";
import { useBlocker, useParams } from "react-router-dom";

import { getAgentConfig, updateAgentConfig } from "@/api";
import { useShellTitle } from "@/components/AppShell";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { resolveConfigSaveFailure } from "@/lib/agent-config";
import { agentActionWarning } from "@/lib/fleet-shell";
import { cn } from "@/lib/utils";
import type { AgentConfig as AgentConfigState } from "@/types";

export function AgentConfig() {
  const { agentId = "" } = useParams<{ agentId: string }>();
  const [config, setConfig] = useState<AgentConfigState | null>(null);
  const [content, setContent] = useState("");
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [warning, setWarning] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const dirty = config !== null && content !== config.content;
  const blocker = useBlocker(dirty);
  useShellTitle("Config");

  const refresh = useCallback(async () => {
    if (!agentId) return;
    setLoading(true);
    setError(null);
    setWarning(null);
    setNotice(null);
    try {
      const next = await getAgentConfig(agentId);
      setConfig(next);
      setContent(next.content);
    } catch (cause) {
      setError(
        cause instanceof Error ? cause.message : "Failed to load agent config.",
      );
    } finally {
      setLoading(false);
    }
  }, [agentId]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  useEffect(() => {
    const beforeunload = (event: BeforeUnloadEvent) => {
      if (!dirty) return;
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", beforeunload);
    return () => window.removeEventListener("beforeunload", beforeunload);
  }, [dirty]);

  useEffect(() => {
    if (blocker.state !== "blocked") return;
    if (window.confirm("Discard unsaved changes?")) {
      blocker.proceed();
    } else {
      blocker.reset();
    }
  }, [blocker]);

  async function reload() {
    if (
      dirty &&
      !window.confirm("Discard unsaved changes and reload the saved config?")
    ) {
      return;
    }
    await refresh();
  }

  async function save() {
    if (!agentId || !config) return;
    const submittedContent = content;
    setSaving(true);
    setError(null);
    setWarning(null);
    setNotice(null);
    try {
      const result = await updateAgentConfig(agentId, submittedContent, config.revision);
      setConfig(result.config);
      setContent(result.config.content);
      if (result.agent.deferred) {
        setWarning("Saved. This agent is busy. Changes will take effect on its next restart.");
        return;
      }
      const restartWarning = agentActionWarning("restart", result.agent);
      setNotice(
        `Saved and restarted ${result.agent.name || result.agent.id}.`,
      );
      setWarning(restartWarning);
    } catch (cause) {
      const detail =
        cause instanceof Error ? cause.message : "Unknown configuration error.";
      let persistedConfig: AgentConfigState | null = null;
      try {
        persistedConfig = await getAgentConfig(agentId);
      } catch {
        // Keep the submitted content when persistence cannot be confirmed.
      }
      const failure = resolveConfigSaveFailure(
        submittedContent,
        persistedConfig,
        detail,
      );
      if (failure.saved && failure.config) {
        setConfig(failure.config);
        setContent(failure.config.content);
      }
      setError(failure.message);
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="min-h-0 flex-1 overflow-y-auto">
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-4 px-4 py-6 md:px-6">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <h1 className="text-xl font-semibold text-foreground">
                Agent config
              </h1>
              {config ? (
                <Badge variant="outline" className="font-mono text-[10px]">
                  {config.exists ? "existing" : "new"}
                </Badge>
              ) : null}
            </div>
            <p
              className="mt-1 truncate font-mono text-xs text-muted-foreground"
              title={config?.path}
            >
              {config?.path || agentId}
            </p>
          </div>
          <div className="flex items-center gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => void reload()}
              disabled={loading || saving}
            >
              <RefreshCw
                className={cn(
                  "size-3.5 motion-reduce:animate-none",
                  loading && "animate-spin",
                )}
              />
              Reload
            </Button>
            <Button
              type="button"
              size="sm"
              onClick={() => void save()}
              disabled={loading || saving || !dirty}
            >
              <Save className="size-3.5" />
              {saving ? "Saving..." : "Save and restart if idle"}
            </Button>
          </div>
        </div>

        {error ? (
          <div
            role="alert"
            className="rounded-md border border-destructive/45 bg-destructive/10 px-3 py-2 text-sm font-medium text-destructive"
          >
            {error}
          </div>
        ) : null}
        {warning ? (
          <div
            role="status"
            className="rounded-md border border-status-warning-border bg-status-warning-bg px-3 py-2 text-sm font-medium text-status-warning"
          >
            {warning}
          </div>
        ) : null}
        {notice ? (
          <div
            role="status"
            className="rounded-md border border-juex-done/30 bg-juex-done/10 px-3 py-2 text-sm text-juex-done"
          >
            {notice}
          </div>
        ) : null}

        <Textarea
          value={content}
          onChange={(event) => setContent(event.target.value)}
          disabled={loading || config === null}
          aria-label="Agent juex.yaml"
          aria-invalid={error ? true : undefined}
          spellCheck={false}
          className="min-h-[20rem] max-h-[calc(100svh-12rem)] resize-y overflow-auto rounded-md bg-card font-mono text-xs leading-5 shadow-[var(--shadow-xs)] sm:min-h-[32rem]"
          placeholder={loading ? "Loading config..." : "models:\n  - provider:model"}
        />
      </div>
    </div>
  );
}
