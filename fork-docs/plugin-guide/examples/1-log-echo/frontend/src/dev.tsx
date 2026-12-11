import React from "react";
import { createRoot } from "react-dom/client";
import type { UiRuntime } from "@cloudreve/ui/runtime.ts";
import type { PluginSdk } from "./types";

// The dev harness runs the plugin outside the application, so it has to stand
// in for the host runtime. In a real plugin this object comes from
// window.__CLOUDREVE_PLUGIN_SDK__.runtime and is never built by hand.
const emptyState = {
  siteConfig: { basic: { config: { themes: "{}", default_theme: "" } } },
  globalState: { preferredTheme: undefined, darkMode: false },
  fileManager: {},
};

const runtime = {
  store: { getState: () => emptyState, subscribe: () => () => undefined, dispatch: () => undefined },
  useSelector: (selector: (state: unknown) => unknown) => selector(emptyState),
  useDispatch: () => () => undefined,
  useNavigate: () => () => undefined,
  useLocation: () => ({ pathname: "/", search: "", hash: "", state: null, key: "dev" }),
  useParams: () => ({}),
  useSearchParams: () => [new URLSearchParams(), () => undefined],
  useNavigation: () => ({ state: "idle" }),
  useRouteError: () => undefined,
  navigate: () => undefined,
  Link: ({ children }: { children?: React.ReactNode }) => <>{children}</>,
  NavLink: ({ children }: { children?: React.ReactNode }) => <>{children}</>,
  Navigate: () => null,
  Outlet: () => null,
  enqueueSnackbar: () => "dev",
  closeSnackbar: () => undefined,
  useSnackbar: () => ({ enqueueSnackbar: () => "dev", closeSnackbar: () => undefined }),
  session: {},
  getLanguage: () => "en-US",
} as unknown as UiRuntime;

const sdk: PluginSdk = {
  pluginId: "log_echo",
  runtime,
  async request<T = unknown>(path: string): Promise<T> {
    if (path.includes("/log")) {
      return {
        path: "/tmp/log_echo.log",
        lines: [
          "2026-01-01T00:00:00Z plugin started pid=1234",
          "2026-01-01T00:00:15Z heartbeat",
          `mock request: ${path}`,
        ],
      } as T;
    }
    throw new Error(`mock SDK has no response for ${path}`);
  },
};

window.__CLOUDREVE_PLUGIN_SDK__ = sdk;

import("./index").then(({ default: TmpLogTab }) => {
  createRoot(document.getElementById("root")!).render(<TmpLogTab />);
});
