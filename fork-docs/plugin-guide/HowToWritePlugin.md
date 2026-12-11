# How to Write a Plugin

**Note: the plugin feature is still in active dev. some improper or buggy thing can be caused here, MUST report the root cause instead of hack in the plugin**

## Plugin Archive

We use an archive to install plugins.

example:
```text
my_plugin.tar/
  manifest.json
  bin/plugin
  ui/index.js
```

Read `pkg/plugin/archive.go` (`ExtractArchive` and its limit comments),
`pkg/plugin/manifest.go` (`Manifest`, `UI`, `Manifest.Validate`), and
`pkg/plugin/manager.go` (`Manager.Install`).

## Process

Read the comment and `cmd.Env` block in `pkg/plugin/manager.go` →
`Manager.start`. The plugin database environment is documented in
`pkg/plugin/database.go` → `postgresRelay.Env`.


## HTTP endpoints and identity

Read:

- `routers/router.go` → plugin and admin/plugin route groups
- `routers/controllers/plugin.go` → `PluginProxy` (path handling, identity
  claims, response behavior)
- `pkg/plugin/manager.go` → `Manager.Proxy` (header stripping, identity
  injection, trust boundary)
- `assets/src/plugin/PluginPage.tsx` → `pluginRequest` (SDK behavior and the
  top-level `code` caveat)

## Calling core from the plugin process

Read `middleware/plugin.go` → `PluginIDHeader`, `PluginSecretHeader`,
`PluginActAsHeader`, and the `PluginAuth` comment.

## Browser UI

Read:
`assets/packages/sdk` -> `definePlugin` to register the plugin frontend
`assets/packages/client` for server api
`assets/packages/ui` for reusable components shared from server (still in migrating)

## Plugin database

Read `pkg/plugin/database.go`:

- `Database` for lifecycle and isolation contract
- `PostgresDatabase` / `Provision` for schema behavior
- `PostgresDatabase.StartRelay` for the per-plugin socket
- `postgresRelay.Env` for the exact plugin environment
- `postgresRelay` for protocol handling and cancellation


## Lifecycle

Read the comments on these methods in `pkg/plugin/manager.go`:

- `Manager.Start`
- `Manager.Install`
- `Manager.SetEnabled`
- `Manager.Uninstall`
- `PluginState.watch`


## Admin API

Read the `admin/plugin` group in `routers/router.go` and the handlers in
`routers/controllers/plugin.go`:

- `AdminListPlugins`
- `AdminUploadPlugin`
- `AdminSetPluginEnabled`
- `AdminUninstallPlugin`