# Requirements

* A plugin can serve its own http api
* A plugin can nest its UI under a tab of cloudreve site
* A plugin can reuse the same db, no need admin config, but need isolation, avoid corrupt cloudreve data
* A plugin can op the server and op user file

# Simplification

* ONLY consider PostgreSQL + Linux x64
* ONLY consider React for frontend
* ONLY consider single master node
* Seen plugin as system code, give full trust and privilege

# Design

- Plugin is a separate OS process, communicate via unix socket.
- Server serves plugin frontend asset and proxies api
- Plugin call http api to op server.
- New header `X-Cloudreve-Act-As: <user_id>` to runs as some user.
- Server relay the db connection to plugin.
- Via PostgreSQL, use schema for db isolation.
