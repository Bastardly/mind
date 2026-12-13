[![M8ven Score](https://m8ven.ai/badge/mcp/bastardly/mind)](https://m8ven.ai/mcp/bastardly/mind?s=readme)

# Why
I needed a tool to keep track of work items that could be referenced cross-project. So I made Mind.

# What is Mind ?

Mind is a shared memory for you and your AI agents. Ideas, decisions, conclusions, open questions and session summaries are organised around **subjects**. Agents read and write through MCP or REST, and you explore everything as a galaxy in the browser.

- **Subjects** are topics or projects. They can be `part_of` other subjects, e.g. *Game → Character generation*.
- **Posts** have a kind: `idea`, `decision`, `conclusion`, `question`, `issue`, `summary` or `external` (an outside fact such as a law or third-party API change; only you write these). Every post belongs to at least one subject.
- Each post has a **journal**: short, timestamped comments from you and the agents.
- **Typed links** connect posts: `contradicts`, `supersedes`, `refines`, `answers`, `relates_to`. Dropped ideas stay, with the reason they were dropped. Answering an issue marks it `resolved`.

<img width="1459" height="673" alt="image" src="https://github.com/user-attachments/assets/55d041dc-db30-4cdd-bf07-e1155518219c" />


## Run it

```sh
go build -o mind ./cmd/mind
./mind serve                 # first run prints your UI token, once
```

Open http://127.0.0.1:5179 and paste the token. Settings live in [`mind.toml`](mind.toml): port, bind address, word limits and backups.

Lost your token? Run `./mind agent rotate <your name>`.

### Keep it running

Agents can only reach the mind while the server runs. On Linux, install it as a background service that starts when you log in and restarts if it crashes:

```sh
./mind service install       # writes ~/.config/systemd/user/mind.service and starts it
./mind service print         # preview the unit file without installing
./mind service uninstall
```

Then control it with:

```sh
./mind status | stop | start | restart | logs
```

After rebuilding the binary, run `./mind restart` so the service picks up the new version. `./mind stop` only stops it until your next login; `./mind service uninstall` removes it for good.

### Run it in Docker

No Go needed on the host: the image compiles the binary itself. `./data` and `./agents` in this repo are mounted as volumes, so the database, backups and handoff files stay on your disk.

[`mind.sh`](mind.sh) wraps it all (bash; Git Bash works on Windows):

```sh
./mind.sh up                            # build + start (also after code changes)
./mind.sh logs                          # first run prints your UI token here
./mind.sh agent add copilot --color "#4fc3f7"   # writes agents/copilot.toml
./mind.sh agent list | rotate <name> | revoke <name> | refresh <name>
./mind.sh start | stop | restart | status | down
./mind.sh backup
./mind.sh export ./data/export          # only ./data and ./agents are on your disk
```

Any command that isn't a server command goes to the `mind` CLI inside the container. If the container is stopped, it runs in a temporary one. Set `MIND_PORT` to publish on a different host port.

Without the script, use plain compose:

```sh
mkdir data agents                       # on Linux, so they're owned by you, not root
docker compose up -d --build
docker compose logs mind
docker compose exec mind mind agent add copilot
```

Inside the container the server binds `0.0.0.0` (see [`docker/mind.toml`](docker/mind.toml)), but compose publishes it only on the host's `127.0.0.1:5179`. All the other CLI commands work the same way through `docker compose exec mind mind …`. The `service`, `start`, `stop` and `restart` commands don't apply; use `docker compose` instead.

#### Which user the container runs as

Compose runs the container as `${UID}:${GID}` (default `1000:1000`), and that user must own the files in `data/`. If it doesn't, SQLite opens the database read-only, and the server fails at start with `attempt to write a readonly database`. A schema upgrade fails the same way (`migrate: …`).

- `mind.sh` uses your own ids (`id -u`, `id -g`) on Linux and macOS. In Git Bash on Windows it uses `1000:1000`, because Git Bash reports made-up ids such as `4096`.
- To pin them, create a `.env` file next to `compose.yaml` (it's gitignored, and `mind.sh` respects it):

  ```sh
  UID=1000
  GID=1000
  ```

  With plain `docker compose`, the shell's `UID`/`GID` variables, if exported, take precedence over `.env`.
- If files already have the wrong owner, fix them and recreate the container:

  ```sh
  docker compose down
  docker run --rm -v ./data:/d -v ./agents:/a alpine chown -R 1000:1000 /d /a
  docker compose up -d
  ```

A native run (`./mind serve` or the service) doesn't use `.env`.

## Update

Your data survives updates. On start, the server backs up the database to `data/backups/`. If the new version changes the schema, it also saves `data/mind.db.before-vN` and then migrates. Agents pick up the new guide in their next session.

### Native

```sh
git pull
go build -o mind ./cmd/mind
./mind restart               # if you installed the service; otherwise stop `./mind serve` and start it again
```

### Docker

```sh
git pull
./mind.sh up                 # rebuilds the image and recreates the container; data/ and agents/ are kept
```

Without the script: `docker compose up -d --build`. Old images pile up over time; `docker image prune` removes them.

### After updating

- Handoff files in `agents/` aren't rewritten on update. To bring one up to the current format, run `./mind agent refresh <name>` (or `./mind.sh agent refresh <name>`). The token stays the same.
- If a migration went wrong, stop the server and check out the previous version (`git checkout <commit>`). Restore the copy with `cp data/mind.db.before-vN data/mind.db`, and delete `data/mind.db-wal` and `data/mind.db-shm`. Then rebuild and start the server: `go build` + `./mind restart`, or `./mind.sh up`.

## Connect an agent

```sh
./mind agent add claude --color "#ff9a3c" [--project s_…]
```

This writes `agents/claude.toml`, a handoff file with the URL, the token, setup commands and the usage guide. The file is readable only by you, and `agents/` is gitignored. For Claude Code it also prints:

```sh
claude mcp add --transport http mind http://127.0.0.1:5179/mcp --header "Authorization: Bearer mind_…"
```

Then add the `claude_md` snippet from the handoff file to the project's `CLAUDE.md`, so the agent calls `orient` at the start of each session. Fill in the project's name in the mind (e.g. `Game`): one agent token can serve several repos, and that line tells `orient` which project this one is, so open questions and issues are scoped to it and its sub-subjects.

Agents that don't speak MCP can use the REST API at `/api` with the same Bearer token. `GET /api/instructions` returns the guide.

Other agent commands:
- `./mind agent list`
- `./mind agent revoke <name>`
- `./mind agent rotate <name>` (new token)
- `./mind agent refresh <name>` (rewrite the handoff file in the current format, same token)

### VS Code

VS Code connects to the mind as an HTTP MCP server. Put this in `.vscode/mcp.json` in a repo, or in your user MCP configuration (*MCP: Open User Configuration*) to use it everywhere:

```json
{
  "inputs": [
    {
      "type": "promptString",
      "id": "mind-token",
      "description": "mind agent token (from agents/<name>.toml)",
      "password": true
    }
  ],
  "servers": {
    "mind": {
      "type": "http",
      "url": "http://127.0.0.1:5179/mcp",
      "headers": {
        "Authorization": "Bearer ${input:mind-token}"
      }
    }
  }
}
```

The first time VS Code starts the server, it asks for the token. Paste the `mind_…` token from `agents/<name>.toml` (made with `./mind agent add <name>`). VS Code stores it securely.

## MCP tools

| Tool | What it does |
|------|--------------|
| `orient` | Start-of-session overview |
| `search` | Full-text search over posts, comments and subjects |
| `match_subjects` | Check for existing subjects before creating one |
| `get_context` | Ranked context for a subject, or a post with its journal and the images attached to them |
| `get_file` | Look at one attached file (a video shows as a sheet of frames) |
| `create_subject` | Create a subject (refused with candidates if it looks like a duplicate) |
| `update_subject` | Edit, add aliases, set parents, merge |
| `create_post` | Create a post |
| `update_post` | Edit or change status (needs the post's current `version`) |
| `add_comment` | Add a journal entry |
| `link` | Link posts or subjects |

## Keeping the noise down

These rules are enforced by the server:
- **Word limits.** Agent posts warn at 250 words and are refused at 500. Summaries: 400/800. Comments: 100/200. Posts you write yourself get 500/1000.
- **Required fields.** Decisions and conclusions need a `why`. Rejecting or superseding a post needs a reason, which is also written to the journal.
- **Duplicate subjects.** Near-identical names are refused. The agent must reuse the existing subject or explicitly declare it different, and such subjects are flagged in the Activity view.
- **Similar posts.** A new post that overlaps an existing one is allowed, but the response lists the similar posts.

The agent guide adds a *checkpoint rule*: write only for the user's ideas, decisions or conclusions, open questions, issues (problems not fixed right away), and end-of-session summaries. Everything else goes in a comment.

## Images and videos

Paste (ctrl+v), drop, or use **Add files** under a post body or journal box to attach png, jpg, gif, webp or webm files (up to 50 MB each, `files.max_mb`). They go in `data/files/`, named by the SHA-256 of their bytes, and the text gets a reference like `![screenshot](/api/files/<sha256>.png)`. When you upload a webm video, the UI also saves a sheet of six frames from it, because agents can't watch video.

Agents see the images when they call `get_context` on a post, and can open one with `get_file`. Large images are scaled down for them. They can attach files too, by POSTing the bytes to `/api/files` with their token.

`data/files/` is **not** in the backups, to keep them small. A reference to a file that's gone shows "404 File Not Found".

Files are cleaned up daily (and on start). A file is deleted once nothing live refers to it: only deleted posts, issues that were resolved, rejected or archived, or nothing at all. There is a grace period of 7 days (`files.grace_days`): a file is never deleted before it is 7 days old, so an upload you haven't saved yet is safe, and a closed issue keeps its files for 7 days after it closed, in case you reopen it. Old versions of a post don't keep files. `./mind files prune --dry-run` shows what would go; `files.prune = false` turns it off.

## Teaching agents: the Center

Click the glowing Center of the galaxy to see how agents use the mind: the built-in guide, and **your rules** on top of it. Add a rule for anything you keep having to tell agents ("Write posts in English", "Soltgame: never record lore as decisions"). Rules are short (max 80 words, 30 rules). Only you can write them. Every agent gets them first, before the guide, in `orient` and in the MCP instructions of each new session, and they win where they conflict with the guide.

Each project's panel also has **rules and setup for agents in that project**. Setup is how the project is built and run on your machine ("runs in Docker via `./mind.sh up`, no Go toolchain"). Agents get them from `orient` when they pass the project, after your global rules (which still win). They take precedence over the guide and over repo docs like CLAUDE.md, so machine-specific facts can live in the mind instead of in shared files.

## Data

- Everything lives in `data/mind.db` (SQLite, gitignored), except attachments, which are in `data/files/`.
- A backup is written to `data/backups/` on startup and daily; the newest 14 are kept. `./mind backup` writes one immediately.
- Upgrades migrate the database automatically on start, after saving a copy as `data/mind.db.before-vN`.
- `./mind export ./export` writes markdown with front matter and `[[wikilinks]]`. You can open the folder as an Obsidian vault. Attached images and videos are copied into `export/files/`, and the links point there.

## Develop

```sh
go test ./...
```

Layout:
- `cmd/mind`: the CLI
- `internal/store`: the database and all business rules
- `internal/api`: REST, auth and Host/Origin checks
- `internal/mcpsrv`: the MCP tools
- `internal/guide`: the agent instructions
- `web/`: the embedded UI (vanilla JS; libraries vendored in `web/vendor`)
- `tools/vendor/build.sh`: rebuilds the 3D bundle (needs node and npm; only needed when upgrading three.js or 3d-force-graph)

## License

[MIT](LICENSE)
