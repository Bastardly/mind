[![M8ven Score](https://m8ven.ai/badge/mcp/bastardly/mind)](https://m8ven.ai/mcp/bastardly/mind?s=readme)

# Mind

Mind is a local, shared memory for you and your AI agents. Record a decision once, link it to the projects it affects, and let the next agent see **what changed and why**. Explore your notes in the browser or retrieve them through MCP or REST.

[Native setup](#native-setup) · [Docker setup](#docker-setup) · [Connect an agent](#connect-an-agent) · [Set a token budget](#set-a-token-budget) · [Update](#update) · [Backups and export](#data)

## Quick start

Choose **one** setup. Both include the web UI and SQLite. You don't need Node.js or a separate database server.

| If you have… | Follow | Settings |
|---|---|---|
| [Go](https://go.dev/dl/) 1.26.11 or newer | [Native setup](#native-setup) | [mind.toml](mind.toml) |
| Docker with Compose v2 | [Docker setup](#docker-setup) | [docker/mind.toml](docker/mind.toml) |

If you haven't downloaded the source yet, clone it first. Run all commands from the repository root.

```sh
git clone https://github.com/kmdfha/mind.git
cd mind
```

### Native setup

**Linux or macOS**

```sh
go build -o mind ./cmd/mind
./mind serve
```

**Windows PowerShell**

```powershell
go build -o mind.exe .\cmd\mind
.\mind.exe serve
```

Keep the terminal open. Copy the **UI token** printed on first launch and [open Mind](#open-mind). Use a second terminal for other commands. In PowerShell, replace `./mind` with `.\mind.exe` in the examples below.

### Docker setup

Start Docker first. The image builds Mind for you, so you don't need Go. Choose either the Bash wrapper or plain Compose.

**Bash** (including Git Bash on Windows):

```sh
./mind.sh up
./mind.sh logs
```

Copy the **UI token** from the first startup logs. Press `Ctrl+C` to stop following the logs; the container keeps running.

**Plain Docker Compose** (including PowerShell):

On Linux, run `mkdir -p data agents` first so Docker doesn't create root-owned directories. See [Docker file ownership](#docker-file-ownership) for permissions troubleshooting.

```sh
docker compose up -d --build
docker compose logs mind
```

Copy the **UI token** from the logs. Both Docker options keep `data/` and `agents/` on your host. To change the host port, put `MIND_PORT=5180` in `.env` next to [compose.yaml](compose.yaml), repeat the startup command, and use that port in your browser and agent URLs.

### Open Mind

1. Open <http://127.0.0.1:5179> and paste your **UI token**. Keep it private; agents get separate tokens.
2. Choose **+ Subject**, select **project**, and name it something like `Game`.
3. Add a post to the project. Open it in the galaxy to see its details.
4. [Connect an agent](#connect-an-agent) or jump to [token budgets](#set-a-token-budget) if you're already connected.

**Lost the UI token?** Mind prints it only when it creates your user. Issue a replacement with `./mind agent rotate user`, `./mind.sh agent rotate user` or `docker compose exec mind mind agent rotate user`. Replace `user` if you chose a different name on first launch.

## Set a token budget

**Pass `budget` on each `get_context` request.** It limits the text Mind returns for one subject or project. It isn't a server setting, so native and Docker users do exactly the same thing. It doesn't limit `orient`, individual posts, the conversation or the model's reply.

| `budget` | Estimated tokens | When to use it |
|---|---:|---|
| `"brief"` | 1,000 | Quick checks or smaller context windows |
| `"standard"` | 4,000 | Everyday project work |
| `"deep"` | 12,000 | Investigating decisions and their history |
| `"2000"` | 2,000 | Custom: any whole number from 512 to 100,000 as a string |
| Omitted | No overall budget | Original ranking and section limits |

**In chat**, try this with your own project name:

> Read the Game project using Mind's `get_context` with `budget: "brief"`. Tell me what was left out before requesting more.

For a recurring preference, add a [project rule](#teaching-agents-the-center) such as “Use brief for subject context unless I ask for more detail.” The agent still needs to pass the argument on each call.

**MCP:** replace `s_…` with a subject or project ID from `orient` or `search`. These are the arguments to `get_context`:

```json
{
  "id": "s_…",
  "budget": "2000"
}
```

**REST:** use the same ID and your usual agent authorization header:

```http
GET /api/subjects/s_…/context?budget=2000
```

Budgeted REST calls return the same Markdown as MCP. Omit `format` or use `format=md`; `format=json` conflicts with a budget. Without `budget`, REST still defaults to JSON.

**How to read the result:** Mind tries current focus, shared pins, external constraints and decisions first. It skips entries that won't fit and reports omissions by section. For example:

```text
Budget: ~943/1000 tokens (3 bytes/token).
Omitted: Ideas 4; Recent comments 6. Increase budget or per_section, or open a post by ID.
```

- Near the limit? Increase `budget`.
- Plenty of space but posts missing? Increase `per_section`, the number of posts considered per section (default 10).
- Need one post's full journal? Request its `p_…` ID without a budget.

Mind estimates one token per three UTF-8 bytes, including the report. Actual counts vary by model and language. Leave room for other inputs and the reply. See [MCP context budgets](docs/specs/04-mcp.md#context-budgets) and the [REST reference](docs/specs/03-rest-api.md).

## Explore the galaxy

- **Subjects** are topics or projects. They can be `part_of` other subjects, e.g. *Game → Character generation*.
- **Posts** have a kind: `idea`, `decision`, `conclusion`, `question`, `issue`, `summary` or `external` (an outside fact such as a law or third-party API change; only you write these). Every post belongs to at least one subject.
- Each post has a **journal**: short, timestamped comments from you and the agents.
- **Typed links** connect posts: `contradicts`, `supersedes`, `refines`, `answers`, `relates_to`. Dropped ideas stay, with the reason they were dropped. Answering an issue marks it `resolved`.

- **Favorites** are personal. **Shared pins** highlight posts for everyone. **Current focus** tells agents which topics matter now. Optional review dates appear in **Reviews**.
- Open a project and change **Direct posts** to **Connections** to see what it shares with other projects and follow explicit links. Unrelated stars dim while you explore. **From other projects** shows where contributions were written instead.
- In **Filters**, choose **Save as…** to reuse a named setup across browsers. Switch presets beside **Search** or choose `--Show all--` to clear filters. **Activity** follows the same selection; **Who** means the person or agent performing the action. Set **Active within** to **Any time** to bring back Activity’s own date buttons.

<img width="1459" height="673" alt="Mind's galaxy of connected subjects and posts" src="https://github.com/user-attachments/assets/55d041dc-db30-4cdd-bf07-e1155518219c" />


## Keep it running

### Linux background service

Agents can only reach Mind while the server runs. Stop the foreground server with `Ctrl+C` before installing the systemd user service. It starts at login and restarts on failure.

```sh
./mind service print         # preview the unit file without installing
./mind service install       # writes ~/.config/systemd/user/mind.service and starts it
./mind status
```

After rebuilding the binary, run `./mind restart` so the service picks up the new version. `./mind stop` only stops it until your next login; `./mind service uninstall` removes it for good.

Use `./mind logs` to follow the service and `./mind start` to start it again.

### Docker commands

No Go needed on the host: the image compiles the binary itself. `./data` and `./agents` in this repo are mounted as volumes, so the database, backups and handoff files stay on your disk.

[`mind.sh`](mind.sh) wraps it all (bash; Git Bash works on Windows):

```sh
./mind.sh status
./mind.sh backup
./mind.sh export ./data/export          # only ./data and ./agents are on your disk
```

Any command that isn't a server command goes to the `mind` CLI inside the container. If the container is stopped, it runs in a temporary one. Set `MIND_PORT` to publish on a different host port.

Use `./mind.sh stop`, `./mind.sh start` or `./mind.sh restart` to control the container. `./mind.sh down` removes it but keeps your data.

Inside the container the server binds `0.0.0.0` (see [`docker/mind.toml`](docker/mind.toml)), but compose publishes it only on the host's `127.0.0.1:5179`. All the other CLI commands work the same way through `docker compose exec mind mind …`. The `service`, `start`, `stop` and `restart` commands don't apply; use `docker compose` instead.

### Docker file ownership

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

### 1. Create an agent

With Mind running, choose **one** command for your setup. Replace `codex` with `claude`, `copilot` or another name if needed.

| Setup | Command |
|---|---|
| Native | `./mind agent add codex` |
| Docker with Bash | `./mind.sh agent add codex` |
| Docker Compose | `docker compose exec mind mind agent add codex` |

Mind writes `agents/<name>.toml` with the connection details and a private **agent token**. Use that token, not your browser's UI token. Give each agent its own name and keep these files out of version control.

### 2. Choose your client

<details>
<summary><strong>Codex CLI</strong></summary>

Add this [MCP configuration](https://developers.openai.com/codex/mcp/) to `~/.codex/config.toml` (`$HOME\.codex\config.toml` on Windows):

```toml
[mcp_servers.mind]
url = "http://127.0.0.1:5179/mcp"
bearer_token_env_var = "MIND_AGENT_TOKEN"
```

In the terminal where you'll run Codex, use the prompt for your shell. Paste the agent token without `Bearer` or quotes.

**Bash**

```bash
read -rsp 'Mind agent token: ' MIND_AGENT_TOKEN
echo
export MIND_AGENT_TOKEN
```

**PowerShell 7+**

```powershell
$env:MIND_AGENT_TOKEN = Read-Host 'Mind agent token' -MaskInput
```

Run `codex` in that terminal and enter `/mcp` to check for `mind`. Repeat the prompt in each new terminal unless your environment already supplies `MIND_AGENT_TOKEN`.

</details>

<details>
<summary><strong>Claude Code</strong></summary>

1. In your project directory, run the `claude mcp add` command from `agents/<name>.toml`.
2. Copy only the `claude_md` instructions into `CLAUDE.md`. Fill in the project's name in Mind so Claude calls `orient` for the right project at the start of each session.

</details>

<details>
<summary><strong>VS Code / GitHub Copilot</strong></summary>

Run **MCP: Open User Configuration** for all workspaces, or edit `.vscode/mcp.json` for one repository. Merge these entries if you already have MCP servers:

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

Run **MCP: List Servers**, select `mind` and start it. Paste the agent token when prompted.

</details>

<details>
<summary><strong>Other MCP clients or REST</strong></summary>

Use `Authorization: Bearer <agent-token>` with either endpoint:

- **MCP (Streamable HTTP):** `http://127.0.0.1:5179/mcp`
- **REST:** `http://127.0.0.1:5179/api`. Try `GET /api/instructions` to retrieve the agent guide.

</details>

### 3. Check the connection

Start a new agent session and ask, substituting your project name:

> Call Mind's `orient` for the project Game. Tell me its subject ID and any open questions.

You should see a project ID starting with `s_`, even if there are no open questions.

### Optional: choose a context budget

Add this preference to `AGENTS.md` (Codex), `CLAUDE.md` (Claude Code) or `.github/copilot-instructions.md` (Copilot):

> When calling Mind's `get_context` for a subject or project, pass `budget: "brief"` unless I ask for more detail.

The agent passes the budget on each request. It's not a setting in `agents/<name>.toml` or `mcp.json`. See [Set a token budget](#set-a-token-budget) for other sizes.

<details>
<summary><strong>Agent options and maintenance</strong></summary>

When creating an agent, add `--color "#ff9a3c"` to choose its star colour or `--project s_…` to set a default project.

For Docker, replace `./mind` below with `./mind.sh` or `docker compose exec mind mind`.

- `./mind agent list` — list agents.
- `./mind agent revoke <name>` — disable access.
- `./mind agent rotate <name>` — issue a replacement token.
- `./mind agent refresh <name>` — update the handoff file without changing the token.

</details>

## Cross-project research

Ask your agent: *“Check Mind for similar SQLite locking errors in other projects. Tell me what was tried, what was verified and whether the versions match. Don't change anything.”*

After `orient` selects the current project, the agent can call `discover_related` with `{"q":"SQLite SQLITE_BUSY database locked"}` or `{"id":"p_…"}`. With just an ID, Mind also uses the latest substantive journal note and up to two older notes relevant to the post. Supply `q` with the ID to use your terms and the post instead. Mind searches posts and journals by word overlap. It ranks them by one score that blends keyword relevance, how many of your words each post shares, how recently it was active and whether it was resolved, so an old fix stays findable. Each lead shows the words it matched. Because other projects name things differently, agents are told to also search the symptom in general terms. The **agent** evaluates meaning, tries alternative terms and checks the original evidence. A resolved issue is not proof that the same fix will work here.

When `orient` resolves a project, it asks the agent to check for related work when you name a topic, feature or issue, or ask what's next with a current focus. When an agent creates an issue, question, decision or idea, `create_post` reminds it to search with that post's ID and to put useful findings in a comment on that post. If you later add or correct a component, symptom or constraint the first search missed, the agent should check again using the combined context. You don't need to ask for research. Agents should skip routine tasks, general overviews and duplicate searches, and report only useful findings. Clients can delegate to a read-only researcher or check directly. Mind doesn't launch agents, contact a model provider or write links automatically. Your client may send retrieved text to its model provider. No embedding service or new configuration is required.

## MCP tools

| Tool | What it does |
|------|--------------|
| `orient` | Start-of-session overview |
| `set_focus` | Manage the agent's own focus entries for the current project |
| `search` | Full-text search over posts, comments and subjects |
| `discover_related` | Leads from other projects by `q`, post `id` or both, each showing the words it matched. Optional `budget` (default `brief`) applies only to this response and sets how many leads: 3 at `brief`, 10 at `standard`, 25 at `deep`. |
| `match_subjects` | Check for existing subjects before creating one |
| `get_context` | Ranked subject or project context (optional `budget`: `"brief"`, `"standard"`, `"deep"` or e.g. `"2000"` estimated tokens), or a post with its journal and attachments |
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
