import React from "react";
import type { PluginSdk } from "./types";
import "./styles.css";

interface UserCount {
  id: number;
  email: string;
  nick: string;
  files: number;
  delta: number;
}

interface Snapshot {
  counted_at: string;
  has_previous: boolean;
  total: number;
  users: UserCount[];
  error?: string;
}

function formatTime(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return value;
  }
  return date.toLocaleString();
}

function deltaLabel(delta: number, hasPrevious: boolean): string {
  if (!hasPrevious) {
    return "—";
  }
  return delta > 0 ? `+${delta}` : String(delta);
}

export default function FileCountTab() {
  const [data, setData] = React.useState<Snapshot | null>(null);
  const [error, setError] = React.useState("");
  const [loading, setLoading] = React.useState(false);

  const load = React.useCallback(async (force: boolean) => {
    setLoading(true);
    setError("");
    try {
      const sdk: PluginSdk = window.__CLOUDREVE_PLUGIN_SDK__;
      const path = force
        ? `/plugin/${sdk.pluginId}/count`
        : `/plugin/${sdk.pluginId}/status`;
      const result = await sdk.request<Snapshot>(
        path,
        force ? { method: "POST" } : undefined,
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
      if (alive) {
        void load(false);
      }
    };
    tick();
    const timer = window.setInterval(tick, 5000);
    return () => {
      alive = false;
      window.clearInterval(timer);
    };
  }, [load]);

  const users = data?.users ?? [];

  return (
    <div className="cr-p-4">
      <div className="cr-mb-4 cr-flex cr-flex-wrap cr-items-start cr-justify-between cr-gap-3">
        <div>
          <h2 className="cr-m-0 cr-font-sans">File Count</h2>
          <div className="cr-mt-1 cr-text-sm cr-text-slate-600">
            {data
              ? `Last count: ${formatTime(data.counted_at)} · ${users.length} active user${
                  users.length === 1 ? "" : "s"
                } · ${data.total} files`
              : "Loading..."}
            {loading ? " (refreshing)" : ""}
          </div>
        </div>
        <button
          type="button"
          data-testid="file-count-refresh"
          className="cr-rounded-md cr-bg-blue-600 cr-px-3 cr-py-2 cr-text-sm cr-font-medium cr-text-white hover:cr-bg-blue-700 disabled:cr-opacity-60"
          disabled={loading}
          onClick={() => void load(true)}
        >
          Count now
        </button>
      </div>

      {error ? (
        <div className="cr-mb-3 cr-rounded-md cr-bg-red-50 cr-p-3 cr-text-red-700">
          {error}
        </div>
      ) : null}

      {data?.error ? (
        <div className="cr-mb-3 cr-rounded-md cr-bg-amber-50 cr-p-3 cr-text-amber-800">
          Last count failed: {data.error}
        </div>
      ) : null}

      <div className="cr-overflow-x-auto cr-rounded-md cr-border cr-border-slate-200">
        <table className="cr-w-full cr-border-collapse cr-text-left cr-text-sm">
          <thead className="cr-bg-slate-50 cr-text-slate-600">
            <tr>
              <th className="cr-px-3 cr-py-2 cr-font-medium">User</th>
              <th className="cr-px-3 cr-py-2 cr-text-right cr-font-medium">Files</th>
              <th className="cr-px-3 cr-py-2 cr-text-right cr-font-medium">Delta</th>
            </tr>
          </thead>
          <tbody>
            {users.map((user) => (
              <tr
                key={user.id}
                data-testid={`file-count-row-${user.id}`}
                className="cr-border-t cr-border-slate-100"
              >
                <td className="cr-px-3 cr-py-2">
                  <div className="cr-font-medium">{user.nick || user.email}</div>
                  <div className="cr-text-xs cr-text-slate-500">{user.email}</div>
                </td>
                <td className="cr-px-3 cr-py-2 cr-text-right cr-font-mono">
                  {user.files}
                </td>
                <td
                  className={`cr-px-3 cr-py-2 cr-text-right cr-font-mono ${
                    user.delta > 0
                      ? "cr-text-emerald-600"
                      : user.delta < 0
                        ? "cr-text-red-600"
                        : "cr-text-slate-500"
                  }`}
                >
                  {deltaLabel(user.delta, data?.has_previous ?? false)}
                </td>
              </tr>
            ))}
            {!users.length ? (
              <tr>
                <td className="cr-px-3 cr-py-6 cr-text-center cr-text-slate-500" colSpan={3}>
                  {data ? "No active users." : "Loading..."}
                </td>
              </tr>
            ) : null}
          </tbody>
        </table>
      </div>
    </div>
  );
}
