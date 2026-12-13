# 07 · Ops & security

| Item | Status |
|------|--------|
| Binds to 127.0.0.1 by default; non-loopback prints a plaintext-token warning | ✅ |
| Host/Origin checks on all routes (DNS rebinding protection) | ✅ |
| Tokens stored as SHA-256 hashes; revocable | ✅ |
| Backups: `VACUUM INTO` on startup + daily, keep N; `mind backup` | ✅ |
| `mind export <dir>`: markdown + front matter (works in Obsidian). Attachments referenced in bodies, `why` and journals are copied to `<dir>/files/` and links rewritten to `../files/<name>`; a missing file becomes "*(404 File Not Found: name)*". Tested on a copy of real data | ✅ |
| README: install, run, update (native and Docker, with rollback), connect an agent (Claude Code, VS Code) | ✅ |
| `mind service install/uninstall/print`: systemd user service (starts at login, restarts on crash); unit checked with `systemd-analyze verify` | ✅ |
| `mind start / stop / restart / status / logs` control the installed service | ✅ |
| Docker: multi-stage `Dockerfile` (no Go needed on host) + `compose.yaml`; binds 0.0.0.0 in the container, published on host 127.0.0.1 only; `data/` and `agents/` are bind-mounted volumes | ✅ |
| Docker runs as `${UID}:${GID}`, which must own `data/` (otherwise SQLite opens it read-only). `mind.sh` uses `id -u`/`id -g`, but `1000:1000` in Git Bash (which reports made-up ids like 4096). A gitignored `.env` pins them | ✅ |
| MIT license (`LICENSE`) | ✅ |
| Attachments in `data/files/` (`[files] dir`, `max_mb`), outside the backups. Uploads are size-capped and type-sniffed server-side (no SVG). Served only with a token, with `nosniff` and a sandbox CSP | ✅ |
| Attachment cleanup daily and on start (see 01), `mind files prune [--dry-run]` | ✅ |
