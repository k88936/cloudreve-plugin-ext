# Media Shelf

A frontend-only plugin. Its UI is a thin page over the site's own file manager:
it renders the site's real `GridFile` cards for the user's root folder, uses the
site's selection, thumbnails and double-click actions, and mounts the site's
`ImageViewer`.

There are no plugin HTTP endpoints. The executable exists only because the
plugin contract requires one; it serves `/health` and nothing else.

## What it demonstrates

- `@cloudreve/plugin-sdk`: `definePlugin(MediaShelf)` links the plugin bundle's
  packages to the site (store, session, router, snackbar, i18n and api client)
  and wraps the page in `UiRoot`. The plugin does not call `setUiRuntime` or
  `configureClient` by itself.
- The SDK re-exports the view components and the store hooks, so the plugin
  imports `GridFile`, `ImageViewer`, `useAppDispatch`, `useAppSelector`,
  `defaultPath`, `navigateReconcile` and friends from one package.
- No store or reducer is created in the plugin. The page dispatches the site's
  own thunks and renders the site's real `GridFile` cards for the site file
  manager index 0.
- `ImageViewer` is the site viewer. Double-clicking an image opens it inside the
  plugin page.

## Build and install

```sh
./build.sh
```

The archive is `build/media_shelf.tar.gz`. Upload it in the site's plugin
management page and enable it. The plugin needs the main package for the
Media Shelf tab.

## Local frontend build

The example aliases `@cloudreve/ui`, `@cloudreve/actions` and
`@cloudreve/client` to `assets/packages`, so their dependencies (MUI, redux,
i18next, ...) resolve from `assets/node_modules`. Install the Cloudreve
frontend dependencies first if they are missing.

```sh
cd frontend
npm install
npm run build
```
