# API Proxy AgentFlow

Receive text tasks from the local API Proxy gateway in new private Pi Roam sessions. This server-only plugin exposes `apx-flow` on Pi Roam's owner-only local command channel. No HTTP endpoint is added. Processes running as the same OS user can use that channel. Tasks use the default instance's model and may run tools, modify files and incur charges.

## Setup

For Pi Roam 1.12, set a default model and copy this directory to `~/.config/pi/server/default/plugins/apx.flow`. Run `pi-roam apply` and refresh the local agent list in API Proxy. Only this device's folders and the default instance are supported. Keep the plugin loaded during runs. After a restart, check the session in Pi Roam before taking further action; the plugin does not adopt existing sessions or replay tasks.

## Removal

Finish or stop ongoing tasks in Pi Roam, remove the installed plugin directory and run `pi-roam apply`.
