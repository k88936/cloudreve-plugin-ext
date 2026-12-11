export interface PluginSdk {
  pluginId: string;
  request<T = unknown>(path: string, init?: RequestInit): Promise<T>;
}

declare global {
  interface Window {
    __CLOUDREVE_PLUGIN_SDK__: PluginSdk;
  }
}
