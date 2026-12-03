# Next (unreleased)

Nothing released yet since 0.7.2. Changes land here as they are merged.

- **Log files under /home: no more false ProtectHome warning.** The probe warned at every start that ProtectHome hides a path under `/home`, `/root` or `/run/user`, even when a drop-in exposed it (`BindReadOnlyPaths`, `BindPaths`, `ProtectHome=read-only`) and the file was read. It now warns only when the service cannot see the path. Nothing was lost before: only the warning goes away.
