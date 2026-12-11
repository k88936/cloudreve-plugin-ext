import { defineConfig } from "vite";
import { resolve } from "node:path";
import cssInjectedByJsPlugin from "vite-plugin-css-injected-by-js";

export default defineConfig({
  plugins: [cssInjectedByJsPlugin()],
  // The automatic JSX runtime is mapped to the host's React through the import
  // map, so plugin and @cloudreve/ui source both compile without global React.
  esbuild: {
    jsx: "automatic",
  },
  build: {
    outDir: "../build/ui",
    emptyOutDir: true,
    lib: {
      entry: resolve(__dirname, "src/index.tsx"),
      formats: ["es"],
      fileName: () => "index.js",
    },
    rollupOptions: {
      // Provided by the host at runtime through the import map. @cloudreve/ui
      // is NOT external: the package is compiled into the plugin bundle.
      external: ["react", "react/jsx-runtime"],
    },
  },
  server: {
    port: 5174,
  },
});
