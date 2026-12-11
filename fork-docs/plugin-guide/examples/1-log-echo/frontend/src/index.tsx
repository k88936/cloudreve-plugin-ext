import React from "react";
import { setUiRuntime } from "@cloudreve/ui/runtime.ts";
import { UiRoot } from "@cloudreve/ui/theme.tsx";
import { Code } from "@cloudreve/ui/component/Common/Code.tsx";
import { SecondaryButton } from "@cloudreve/ui/component/Common/StyledComponents.tsx";
import type { PluginSdk } from "./types";
import "./styles.css";

// The UI package is bundled into this plugin, so its components need the
// application's state, router and snackbar queue handed to them. That is the
// first thing a plugin does, before rendering anything.
setUiRuntime(window.__CLOUDREVE_PLUGIN_SDK__.runtime);

export default function TmpLogTab() {
  const [data, setData] = React.useState<{ path: string; lines: string[] } | null>(null);
  const [error, setError] = React.useState("");
  const [loading, setLoading] = React.useState(false);

  const load = React.useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const sdk: PluginSdk = window.__CLOUDREVE_PLUGIN_SDK__;
      const result = await sdk.request<{ path: string; lines: string[] }>(
        `/plugin/${sdk.pluginId}/log?tail=200`,
      );
      setData(result);
    } catch (e) {
      setError(String(e && e instanceof Error ? e.message : e));
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    let alive = true;
    const tick = () => {
      if (alive) void load();
    };
    tick();
    const timer = window.setInterval(tick, 5000);
    return () => {
      alive = false;
      window.clearInterval(timer);
    };
  }, [load]);

  const lines = data?.lines ?? [];

  return (
    // UiRoot supplies the application's MUI theme to this bundle's own copy of
    // MUI, which cannot see the host's ThemeProvider through React context.
    <UiRoot>
      <div className="cr-p-1">
        <h2 className="cr-m-0 cr-mb-2">Log Echo</h2>
        <div className="cr-mb-3">
          {data ? `File: ${data.path}` : "Loading..."}
          {loading ? " (refreshing)" : ""}
          <SecondaryButton size="small" sx={{ ml: 2 }} onClick={() => void load()}>
            Refresh
          </SecondaryButton>
        </div>
        {error ? <Code>{error}</Code> : null}
        <pre className="cr-m-0 cr-max-h-[65vh] cr-overflow-auto cr-whitespace-pre-wrap cr-break-words cr-rounded-md cr-p-3">
          {lines.length ? lines.join("\n") : "(no log lines yet)"}
        </pre>
      </div>
    </UiRoot>
  );
}
