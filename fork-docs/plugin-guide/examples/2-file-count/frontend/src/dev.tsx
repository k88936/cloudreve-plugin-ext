import React from "react";
import { createRoot } from "react-dom/client";
import type { PluginSdk } from "./types";

const sdk: PluginSdk = {
  pluginId: "file_count",
  async request<T = unknown>(path: string): Promise<T> {
    if (path.endsWith("/status") || path.endsWith("/count")) {
      return {
        counted_at: new Date().toISOString(),
        has_previous: true,
        total: 4,
        users: [
          { id: 1, email: "admin@example.test", nick: "admin", files: 3, delta: 1 },
          { id: 2, email: "user@example.test", nick: "user", files: 1, delta: 0 },
        ],
      } as T;
    }
    throw new Error(`mock SDK has no response for ${path}`);
  },
};

window.__CLOUDREVE_PLUGIN_SDK__ = sdk;

import("./index").then(({ default: FileCountTab }) => {
  createRoot(document.getElementById("root")!).render(<FileCountTab />);
});
