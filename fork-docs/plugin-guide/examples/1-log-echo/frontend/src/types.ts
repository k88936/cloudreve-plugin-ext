import type { UiRuntime } from "@cloudreve/ui/runtime.ts";

export interface PluginSdk {
  pluginId: string;
  request<T = unknown>(path: string, init?: RequestInit): Promise<T>;
  // The host's implementation of the @cloudreve/ui runtime. Pass it to
  // setUiRuntime() before rendering anything from the package.
  runtime: UiRuntime;
}

declare global {
  interface Window {
    __CLOUDREVE_PLUGIN_SDK__: PluginSdk;
  }
}
