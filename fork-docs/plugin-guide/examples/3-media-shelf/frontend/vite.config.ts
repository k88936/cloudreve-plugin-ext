import { resolve } from "node:path";
import { defineConfig } from "vite";
import cssInjectedByJsPlugin from "vite-plugin-css-injected-by-js";

// The example lives in this repository, so the three packages are aliased to
// their source. Their own dependencies resolve from the repository's
// node_modules, which is where the Cloudreve frontend installs them.
const packages = resolve(__dirname, "../../../../../assets/packages");

export default defineConfig({
  define: {
    // The packages import @reduxjs/toolkit, which reads process.env.NODE_ENV.
    "process.env.NODE_ENV": JSON.stringify("production"),
  },
  plugins: [cssInjectedByJsPlugin()],
  resolve: {
    alias: [
      { find: /^@cloudreve\/client$/, replacement: resolve(packages, "client/src/index.ts") },
      { find: /^@cloudreve\/client\//, replacement: resolve(packages, "client/src") + "/" },
      { find: /^@cloudreve\/actions$/, replacement: resolve(packages, "actions/src/index.ts") },
      { find: /^@cloudreve\/actions\//, replacement: resolve(packages, "actions/src") + "/" },
      { find: /^@cloudreve\/ui$/, replacement: resolve(packages, "ui/src/index.ts") },
      { find: /^@cloudreve\/ui\//, replacement: resolve(packages, "ui/src") + "/" },
      { find: /^@cloudreve\/plugin-sdk$/, replacement: resolve(packages, "sdk/src/index.tsx") },
      { find: /^@cloudreve\/plugin-sdk\//, replacement: resolve(packages, "sdk/src") + "/" },
    ],
  },
  esbuild: {
    jsx: "automatic",
  },
  build: {
    outDir: "../build/ui",
    emptyOutDir: true,
    lib: {
      entry: {
        index: resolve(__dirname, "src/index.tsx"),
        admin: resolve(__dirname, "src/admin.tsx"),
      },
      formats: ["es"],
      fileName: (_format, entryName) => `${entryName}.js`,
    },
    rollupOptions: {
      external: ["react", "react/jsx-runtime"],
      output: {
      },
    },
  },
});
