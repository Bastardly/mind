// Command mind runs the shared-mind server and its admin commands.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/BurntSushi/toml"

	"mind/internal/api"
	"mind/internal/config"
	"mind/internal/files"
	"mind/internal/guide"
	"mind/internal/mcpsrv"
	"mind/internal/model"
	"mind/internal/store"
	"mind/web"
)

const version = "0.1.0"

const usage = `mind: a shared memory for you and your AI agents

Usage:
  mind serve                                  run the server (creates your user token on first run)
  mind agent add <name> [--color #hex] [--project s_…]
                                              register an agent and write agents/<name>.toml
  mind agent list                             list authors
  mind agent revoke <name>                    revoke an agent's token
  mind agent rotate <name>                    issue a new token (works for your user too)
  mind agent refresh <name>                   rewrite agents/<name>.toml in the current format, keeping its token
  mind backup                                 write a backup now
  mind export <dir>                           export everything as markdown (Obsidian-friendly)
  mind files prune [--dry-run]                delete attachments only deleted posts or closed issues refer to
  mind service install|uninstall|print        run mind in the background at login (systemd user service)
  mind start|stop|restart|status|logs         control the installed background service

Global flag:
  -config path                                config file (default ./mind.toml)
`

func main() {
	fs := flag.NewFlagSet("mind", flag.ExitOnError)
	cfgPath := fs.String("config", "mind.toml", "config file")
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	fs.Parse(os.Args[1:])
	args := fs.Args()
	if len(args) == 0 {
		fs.Usage()
		os.Exit(2)
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fatal(err)
	}
	switch args[0] {
	case "serve":
		err = serve(cfg)
	case "agent":
		err = agentCmd(cfg, args[1:])
	case "service":
		err = serviceCmd(*cfgPath, args[1:])
	case "start", "stop", "restart", "status", "logs":
		err = controlCmd(args[0])
	case "backup":
		err = withStore(cfg, func(ctx context.Context, st *store.Store) error {
			path, err := st.Backup(ctx, cfg.Backup.Dir, cfg.Backup.Keep)
			if err == nil {
				fmt.Println("backup written:", path)
			}
			return err
		})
	case "export":
		if len(args) < 2 {
			err = errors.New("usage: mind export <dir>")
			break
		}
		err = withStore(cfg, func(ctx context.Context, st *store.Store) error {
			n, err := st.Export(ctx, args[1], cfg.Files.Dir)
			if err == nil {
				fmt.Printf("exported %d files to %s\n", n, args[1])
			}
			return err
		})
	case "files":
		err = filesCmd(cfg, args[1:])
	case "help", "-h", "--help":
		fs.Usage()
	default:
		fs.Usage()
		os.Exit(2)
	}
	if err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	if e, ok := store.AsError(err); ok {
		fmt.Fprintln(os.Stderr, "error:", e.Message)
	} else {
		fmt.Fprintln(os.Stderr, "error:", err)
	}
	os.Exit(1)
}

func withStore(cfg config.Config, fn func(context.Context, *store.Store) error) error {
	st, err := store.Open(cfg.Server.DB, cfg.Limits)
	if err != nil {
		return err
	}
	defer st.Close()
	return fn(context.Background(), st)
}

func serve(cfg config.Config) error {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	st, err := store.Open(cfg.Server.DB, cfg.Limits)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if _, ok, err := st.HumanAuthor(ctx); err != nil {
		return err
	} else if !ok {
		_, tok, err := st.CreateAuthor(ctx, cfg.User.Name, cfg.User.Color, true, "")
		if err != nil {
			return err
		}
		fmt.Printf("\nCreated your user %q. Your UI token (shown once; paste it into the web UI):\n\n    %s\n\nLost it? Run: mind agent rotate %s\n\n", cfg.User.Name, tok, cfg.User.Name)
	}

	if path, err := st.Backup(ctx, cfg.Backup.Dir, cfg.Backup.Keep); err != nil {
		log.Warn("startup backup failed", "err", err)
	} else {
		log.Info("backup written", "path", path)
	}
	fstore, err := files.New(cfg.Files.Dir, int64(cfg.Files.MaxMB)<<20)
	if err != nil {
		return err
	}
	prune := func() {
		if !cfg.Files.Prune {
			return
		}
		if res, err := files.Prune(ctx, st, fstore, cfg.Files.Grace(), false); err != nil {
			log.Warn("file cleanup failed", "err", err)
		} else if len(res.Removed) > 0 {
			log.Info("file cleanup", "removed", len(res.Removed), "bytes", res.Bytes, "kept", res.Kept)
		}
	}
	prune()
	go func() {
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if path, err := st.Backup(ctx, cfg.Backup.Dir, cfg.Backup.Keep); err != nil {
					log.Warn("daily backup failed", "err", err)
				} else {
					log.Info("backup written", "path", path)
				}
				prune()
			}
		}
	}()

	if !cfg.Server.IsLoopback() {
		log.Warn("listening beyond loopback: tokens travel unencrypted over the network. Only do this on a network you trust.", "bind", cfg.Server.Bind)
	}
	h := api.New(st, fstore, cfg, mcpsrv.Handler(st, fstore, version), web.FS(), log)
	srv := &http.Server{Addr: cfg.Server.Addr(), Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	log.Info("mind is running", "ui", cfg.Server.BaseURL(), "mcp", cfg.Server.BaseURL()+"/mcp")
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func agentCmd(cfg config.Config, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: mind agent add|list|revoke|rotate …")
	}
	switch args[0] {
	case "list":
		return withStore(cfg, func(ctx context.Context, st *store.Store) error {
			list, err := st.ListAuthors(ctx)
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(w, "NAME\tCOLOR\tTYPE\tPROJECT\tSTATE\tID")
			for _, a := range list {
				typ, state := "agent", "active"
				if a.IsHuman {
					typ = "user"
				}
				if a.Revoked {
					state = "revoked"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", a.Name, a.Color, typ, a.ProjectID, state, a.ID)
			}
			return w.Flush()
		})
	case "revoke":
		if len(args) < 2 {
			return errors.New("usage: mind agent revoke <name>")
		}
		return withStore(cfg, func(ctx context.Context, st *store.Store) error {
			if err := st.RevokeAuthor(ctx, args[1]); err != nil {
				return err
			}
			fmt.Println("revoked", args[1])
			return nil
		})
	case "rotate":
		if len(args) < 2 {
			return errors.New("usage: mind agent rotate <name>")
		}
		return withStore(cfg, func(ctx context.Context, st *store.Store) error {
			a, tok, err := st.RotateToken(ctx, args[1])
			if err != nil {
				return err
			}
			if a.IsHuman {
				fmt.Printf("New UI token for %s:\n\n    %s\n", a.Name, tok)
				return nil
			}
			path, err := writeHandoff(cfg, a, tok)
			if err == nil {
				fmt.Println("new token written to", path)
			}
			return err
		})
	case "refresh":
		if len(args) < 2 {
			return errors.New("usage: mind agent refresh <name>")
		}
		return withStore(cfg, func(ctx context.Context, st *store.Store) error {
			path, err := refreshHandoff(ctx, cfg, st, args[1])
			if err == nil {
				fmt.Println("rewrote", path, "(same token)")
			}
			return err
		})
	case "add":
		fs := flag.NewFlagSet("agent add", flag.ExitOnError)
		color := fs.String("color", "#ff9a3c", "star colour for this agent (#rrggbb)")
		project := fs.String("project", "", "default project subject id (s_…) for this agent's workspace")
		if len(args) < 2 || strings.HasPrefix(args[1], "-") {
			return errors.New("usage: mind agent add <name> [--color #hex] [--project s_…]")
		}
		name := args[1]
		fs.Parse(args[2:])
		return withStore(cfg, func(ctx context.Context, st *store.Store) error {
			a, tok, err := st.CreateAuthor(ctx, name, *color, false, *project)
			if err != nil {
				return err
			}
			path, err := writeHandoff(cfg, a, tok)
			if err != nil {
				return err
			}
			fmt.Printf("Registered agent %s (%s). Handoff file: %s\n\nFor Claude Code, run:\n\n    %s\n", a.Name, a.ID, path, mcpAddCmd(cfg, tok))
			return nil
		})
	}
	return fmt.Errorf("unknown agent command %q", args[0])
}

func mcpAddCmd(cfg config.Config, tok string) string {
	return fmt.Sprintf(`claude mcp add --transport http mind %s/mcp --header "Authorization: Bearer %s"`, cfg.Server.BaseURL(), tok)
}

const claudeMD = `## Shared mind
This workspace is connected to the user's shared mind (MCP server "mind").
- Mind project for this workspace: <project name>   (replace with the project's name in the mind, or delete this line)
- At the start of every session, call the mind's ` + "`orient`" + ` tool, passing that project as ` + "`project`" + `.
- Before discussing a topic, call ` + "`get_context`" + ` on its subject.
- Follow the mind's checkpoint rule. Record the user's ideas, decisions, conclusions and open questions, and write one summary at the end of a productive session. Everything else goes in comments on existing posts.
`

// refreshHandoff rewrites an agent's handoff file using the token already in it. The server only
// stores token hashes, so the existing file is the only place the plaintext token lives.
func refreshHandoff(ctx context.Context, cfg config.Config, st *store.Store, name string) (string, error) {
	path := filepath.Join(cfg.Server.AgentsDir, name+".toml")
	var old struct {
		Mind struct {
			Token string `toml:"token"`
		} `toml:"mind"`
	}
	if _, err := toml.DecodeFile(path, &old); err != nil {
		return "", fmt.Errorf("read %s: %w (use `mind agent rotate %s` to issue a new token instead)", path, err, name)
	}
	a, err := st.AuthorByToken(ctx, old.Mind.Token)
	if err != nil {
		return "", fmt.Errorf("the token in %s is no longer valid; use `mind agent rotate %s`", path, name)
	}
	if a.Name != name {
		return "", fmt.Errorf("the token in %s belongs to %q, not %q", path, a.Name, name)
	}
	return writeHandoff(cfg, a, old.Mind.Token)
}

func writeHandoff(cfg config.Config, a model.Author, tok string) (string, error) {
	base := cfg.Server.BaseURL()
	if err := os.MkdirAll(cfg.Server.AgentsDir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(cfg.Server.AgentsDir, a.Name+".toml")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	q := strconv.Quote
	// Shell commands go in TOML literal strings ('…') so they can be copy-pasted as-is, with no \" escapes.
	lit := func(cmd string) string { return "'" + cmd + "'" }
	// Multi-line literal strings keep the guide readable; neither text contains '''.
	ml := func(text string) string { return "'''\n" + text + "'''" }
	fmt.Fprintf(f, `# Mind: agent handoff for %q
#
# Hand this file to the agent. It holds everything the agent needs to use the shared mind:
#   [mind]          where the server is, and this agent's secret token (keep it private)
#   [setup]         how to connect: MCP for Claude Code, a CLAUDE.md snippet, and a REST example
#   [instructions]  how to use the mind well (the same text the MCP server sends)
#
# Preferred: connect over MCP (typed tools). Fallback: REST at [mind].api with
# "Authorization: Bearer <token>"; GET /api/instructions returns the guide.

[mind]
agent    = %s
agent_id = %s
url      = %s
api      = %s
mcp      = %s
token    = %s
project  = %s   # default project subject for this agent's workspace ("" = none)

[setup]
# Copy these commands exactly as written; the single quotes are TOML syntax, not part of the command.
claude_code  = %s
curl_example = %s
claude_md = %s

[instructions]
text = %s
`, a.Name, q(a.Name), q(a.ID), q(base), q(base+"/api"), q(base+"/mcp"), q(tok), q(a.ProjectID),
		lit(mcpAddCmd(cfg, tok)), lit(fmt.Sprintf(`curl -s -H "Authorization: Bearer %s" "%s/api/orient?format=md"`, tok, base)),
		ml(claudeMD), ml(guide.Agent))
	return path, os.Chmod(path, 0o600)
}

func filesCmd(cfg config.Config, args []string) error {
	if len(args) == 0 || args[0] != "prune" {
		return errors.New("usage: mind files prune [--dry-run]")
	}
	dry := len(args) > 1 && args[1] == "--dry-run"
	return withStore(cfg, func(ctx context.Context, st *store.Store) error {
		fstore, err := files.New(cfg.Files.Dir, int64(cfg.Files.MaxMB)<<20)
		if err != nil {
			return err
		}
		res, err := files.Prune(ctx, st, fstore, cfg.Files.Grace(), dry)
		if err != nil {
			return err
		}
		verb := "removed"
		if dry {
			verb = "would remove"
		}
		for _, n := range res.Removed {
			fmt.Printf("%s %s\n", verb, n)
		}
		fmt.Printf("%s %d files (%.1f MB), kept %d (grace %d days)\n", verb, len(res.Removed), float64(res.Bytes)/(1<<20), res.Kept, cfg.Files.GraceDays)
		return nil
	})
}
