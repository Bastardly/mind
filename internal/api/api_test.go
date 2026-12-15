package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mind/internal/api"
	"mind/internal/config"
	"mind/internal/files"
	"mind/internal/mcpsrv"
	"mind/internal/model"
	"mind/internal/store"
)

type env struct {
	t        *testing.T
	srv      *httptest.Server
	userTok  string
	agentTok string
	st       *store.Store
}

func setup(t *testing.T) *env {
	t.Helper()
	cfg := config.Default()
	st, err := store.Open(filepath.Join(t.TempDir(), "mind.db"), cfg.Limits)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	_, userTok, _ := st.CreateAuthor(ctx, "user", "#ffffff", true, "")
	_, agentTok, _ := st.CreateAuthor(ctx, "claude", "#ff9a3c", false, "")
	web := fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>Mind</title>")}}
	fstore, err := files.New(filepath.Join(t.TempDir(), "files"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	h := api.New(st, fstore, cfg, mcpsrv.Handler(st, fstore, "test"), web, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv, userTok: userTok, agentTok: agentTok, st: st}
}

// doRaw is a GET that returns the body as text (for endpoints that return arrays).
func (e *env) doRaw(method, path, tok string) (int, string) {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func (e *env) do(method, path, tok string, body any, hdr ...string) (int, map[string]any) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, r)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i] == "Host" {
			req.Host = hdr[i+1]
		} else {
			req.Header.Set(hdr[i], hdr[i+1])
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	raw, _ := io.ReadAll(res.Body)
	if json.Unmarshal(raw, &out) != nil {
		out = map[string]any{"_raw": string(raw)}
	}
	return res.StatusCode, out
}

func TestSecurity(t *testing.T) {
	e := setup(t)
	if code, _ := e.do("GET", "/api/me", "", nil); code != 401 {
		t.Errorf("no token: %d", code)
	}
	if code, _ := e.do("GET", "/api/me", "mind_wrong", nil); code != 401 {
		t.Errorf("bad token: %d", code)
	}
	if code, _ := e.do("GET", "/api/me", e.agentTok, nil, "Origin", "https://evil.example"); code != 403 {
		t.Errorf("foreign origin: %d", code)
	}
	if code, _ := e.do("GET", "/api/me", e.agentTok, nil, "Host", "evil.example"); code != 403 {
		t.Errorf("rebinding host: %d", code)
	}
	if code, body := e.do("GET", "/api/me", e.agentTok, nil, "Origin", e.srv.URL); code != 200 || body["name"] != "claude" {
		t.Errorf("same origin: %d %v", code, body)
	}
	req, _ := http.NewRequest("GET", e.srv.URL+"/", nil)
	res, _ := http.DefaultClient.Do(req)
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
		t.Errorf("CSP missing: %q", csp)
	}
	res.Body.Close()
	for path, want := range map[string]int{"/p_01abc": 200, "/s_01abc": 200, "/center": 200, "/reviews": 200, "/p_01abc/x": 404, "/nope": 404} {
		res, err := http.Get(e.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != want || (want == 200 && !strings.Contains(string(b), "<title>Mind</title>")) {
			t.Errorf("UI route %s: %d", path, res.StatusCode)
		}
	}
	if code, _ := e.do("POST", "/mcp", "", map[string]any{}); code != 401 {
		t.Errorf("mcp without token: %d", code)
	}
}

func TestRESTFlow(t *testing.T) {
	e := setup(t)
	code, sj := e.do("POST", "/api/subjects", e.agentTok, map[string]any{"name": "Soltgame", "kind": "project"})
	if code != 201 {
		t.Fatalf("create subject: %d %v", code, sj)
	}
	code, dup := e.do("POST", "/api/subjects", e.agentTok, map[string]any{"name": "soltgames"})
	if code != 409 || dup["code"] != store.CodeDuplicate {
		t.Fatalf("duplicate: %d %v", code, dup)
	}
	if code, _ := e.do("POST", "/api/subjects", e.agentTok, map[string]any{"name": "x", "bogus": 1}); code != 400 {
		t.Errorf("unknown field should be rejected: %d", code)
	}
	// Agents can't write as the user.
	if code, r := e.do("POST", "/api/posts", e.agentTok, map[string]any{"kind": "idea", "title": "Barter economy", "subjects": []string{"Soltgame"}, "posted_as_user": true}); code != 400 || !strings.Contains(fmt.Sprint(r["error"]), "as themselves") {
		t.Errorf("agent posted_as_user: %d %v", code, r)
	}
	code, res := e.do("POST", "/api/posts", e.agentTok, map[string]any{"kind": "idea", "title": "Barter economy", "subjects": []string{"Soltgame"}})
	if code != 201 {
		t.Fatalf("create post: %d %v", code, res)
	}
	post := res["post"].(map[string]any)
	id := post["id"].(string)
	long := strings.Repeat("word ", 600)
	if code, _ := e.do("POST", "/api/posts", e.agentTok, map[string]any{"kind": "idea", "title": "t", "body": long, "subjects": []string{"Soltgame"}}); code != 422 {
		t.Errorf("hard limit: %d", code)
	}
	if code, r := e.do("PATCH", "/api/posts/"+id, e.agentTok, map[string]any{"version": 7, "title": "x"}); code != 409 || r["code"] != store.CodeVersion {
		t.Errorf("stale version: %d %v", code, r)
	}
	if code, r := e.do("PATCH", "/api/posts/"+id, e.agentTok, map[string]any{"version": 1, "posted_as_user": true}); code != 400 {
		t.Errorf("agent setting posted_as_user on edit: %d %v", code, r)
	}
	if code, r := e.do("POST", "/api/posts/"+id+"/comments", e.agentTok, map[string]any{"body": "x", "posted_as_user": true}); code != 400 {
		t.Errorf("agent comment as user: %d %v", code, r)
	}
	if code, r := e.do("PATCH", "/api/posts/"+id, e.userTok, map[string]any{"version": 1, "status": "parked"}); code != 200 {
		t.Errorf("update: %d %v", code, r)
	}
	if code, _ := e.do("POST", "/api/posts/"+id+"/comments", e.agentTok, map[string]any{"body": "Coins later maybe"}); code != 201 {
		t.Errorf("comment: %d", code)
	}
	if code, r := e.do("GET", "/api/posts/"+id, e.agentTok, nil); code != 200 || len(r["comments"].([]any)) != 2 {
		t.Errorf("get post: %d %v", code, r)
	}
	if code, _ := e.do("DELETE", "/api/posts/"+id, e.agentTok, nil); code != 403 {
		t.Errorf("agent delete: %d", code)
	}
	for _, path := range []string{"/api/orient", "/api/graph", "/api/activity?since=1d", "/api/search?q=barter", "/api/subjects/match?q=solt", "/api/instructions", "/api/subjects/" + sj["id"].(string) + "/context?format=md"} {
		if code, r := e.do("GET", path, e.agentTok, nil); code != 200 {
			t.Errorf("%s: %d %v", path, code, r)
		}
	}
	// Empty sections must be JSON arrays, not null (the UI iterates them).
	code, empty := e.do("POST", "/api/subjects", e.agentTok, map[string]any{"name": "Empty topic"})
	if code != 201 {
		t.Fatalf("create: %d", code)
	}
	if _, b := e.do("GET", "/api/subjects/"+empty["id"].(string)+"/context", e.agentTok, nil); b["decisions"] == nil || b["ideas"] == nil {
		t.Errorf("null sections in bundle: %v", b)
	}
	if code, _ := e.do("GET", "/api/nope", e.agentTok, nil); code != 404 {
		t.Errorf("unknown endpoint: %d", code)
	}
}

type bearerRT struct{ tok string }

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return http.DefaultTransport.RoundTrip(r)
}

func TestPersonalFilters(t *testing.T) {
	e := setup(t)
	path := "/api/me/filters"
	p := store.FilterPreset{Name: "A & B", Since: "7", HiddenKinds: []string{"idea"}, List: true}
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		if code, _ := e.do(method, path+"?name=test", e.agentTok, p); code != 403 {
			t.Fatalf("agent %s: %d", method, code)
		}
	}
	for _, invalid := range []store.FilterPreset{{Name: " "}, {Name: "test", Since: "2"}} {
		if code, _ := e.do("PUT", path, e.userTok, invalid); code != 400 {
			t.Fatalf("invalid filter: %d", code)
		}
	}
	for _, days := range []string{"7", "90"} {
		p.Since = days
		if code, _ := e.do("PUT", path, e.userTok, p); code != 204 {
			t.Fatalf("save: %d", code)
		}
	}
	var got []store.FilterPreset
	if code, body := e.doRaw("GET", path, e.userTok); code != 200 || json.Unmarshal([]byte(body), &got) != nil || !reflect.DeepEqual(got, []store.FilterPreset{p}) {
		t.Fatalf("presets: %d %s", code, body)
	}
	if code, _ := e.doRaw("DELETE", path+"?name=A%20%26%20B", e.userTok); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	if _, body := e.doRaw("GET", path, e.userTok); strings.TrimSpace(body) != "[]" {
		t.Fatalf("after delete: %s", body)
	}
}

func TestActivityFilters(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/subjects", e.userTok, map[string]any{"name": "Workshop"})
	_, res := e.do("POST", "/api/posts", e.userTok, map[string]any{"kind": "idea", "title": "Earlier", "subjects": []string{"Workshop"}})
	post := res["post"].(map[string]any)
	id := post["id"].(string)
	e.do("POST", "/api/posts/"+id+"/comments", e.agentTok, map[string]any{"body": "Agent comment"})
	e.do("POST", "/api/posts", e.userTok, map[string]any{"kind": "idea", "title": "Later", "subjects": []string{"Workshop"}})
	f := store.ActivityFilters{Targets: []string{id}, HiddenAuthors: []string{post["author_id"].(string)}}
	code, result := e.do("POST", "/api/activity?since=1d&limit=1", e.userTok, f)
	if code != 200 || !strings.Contains(fmt.Sprint(result["_raw"]), "Agent comment") {
		t.Fatalf("expected comment by visible actor on hidden author's post: %d %v", code, result)
	}
	f.Targets = []string{}
	if _, result := e.do("POST", "/api/activity", e.userTok, f); strings.TrimSpace(fmt.Sprint(result["_raw"])) != "[]" {
		t.Fatalf("empty scope: %v", result)
	}
}

func TestPersonalFavorites(t *testing.T) {
	e := setup(t)
	e.do("POST", "/api/subjects", e.userTok, map[string]any{"name": "Workshop"})
	_, res := e.do("POST", "/api/posts", e.userTok, map[string]any{"kind": "idea", "title": "Remember", "subjects": []string{"Workshop"}})
	post := res["post"].(map[string]any)
	id := post["id"].(string)
	list := "/api/me/favorites"
	path := list + "/" + id
	check := func(method, url, tok string, want int) string {
		t.Helper()
		status, body := e.doRaw(method, url, tok)
		if status != want {
			t.Fatalf("%s %s: got %d, want %d", method, url, status, want)
		}
		return body
	}
	check("PUT", list+"/p_missing", e.userTok, 404)
	check("PUT", path, e.userTok, 204)
	check("PUT", path, e.userTok, 204)
	check("GET", list, e.agentTok, 403)
	check("DELETE", path, e.agentTok, 403)
	if body := check("GET", list, e.userTok, 200); strings.Count(body, id) != 1 || !strings.Contains(body, "Remember") {
		t.Fatal(body)
	}
	_, detail := e.do("GET", "/api/posts/"+id, e.userTok, nil)
	current := detail["post"].(map[string]any)
	if detail["favorite"] != true || current["activity_at"] != post["activity_at"] || current["version"] != post["version"] {
		t.Fatal("saving should only change personal state")
	}
	_, other := e.do("GET", "/api/posts/"+id, e.agentTok, nil)
	if _, ok := other["favorite"]; ok {
		t.Fatal("agent saw favorite state")
	}
	for _, remove := range []string{path, "/api/posts/" + id} {
		check("PUT", path, e.userTok, 204)
		check("DELETE", remove, e.userTok, 204)
		if body := check("GET", list, e.userTok, 200); strings.TrimSpace(body) != "[]" {
			t.Fatal(body)
		}
	}
}

func TestMCP(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: e.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerRT{e.agentTok}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	instructions := cs.InitializeResult().Instructions
	if !strings.Contains(instructions, "checkpoint rule") || !strings.Contains(instructions, "run `discover_related`") {
		t.Error("server instructions missing")
	}
	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 13 {
		t.Errorf("tools = %d", len(tools.Tools))
	}
	call := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		r, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return r.Content[0].(*mcp.TextContent).Text, r.IsError
	}
	if out, isErr := call("orient", map[string]any{}); isErr || !strings.Contains(out, "You are claude") || strings.Contains(out, "discover_related") {
		t.Errorf("orient: %s", out)
	}
	out, isErr := call("create_subject", map[string]any{"name": "Soltgame", "kind": "project"})
	if isErr {
		t.Fatalf("create_subject: %s", out)
	}
	if out, isErr := call("create_subject", map[string]any{"name": "Soltgames"}); !isErr || !strings.Contains(out, "candidates") {
		t.Errorf("duplicate subject via MCP: %s", out)
	}
	if out, isErr := call("create_post", map[string]any{"kind": "idea", "title": "x", "subjects": []string{"Soltgame"}, "posted_as_user": true}); !isErr {
		t.Errorf("MCP create_post should not accept posted_as_user: %s", out)
	}
	out, isErr = call("create_post", map[string]any{"kind": "idea", "title": "Procedural dungeons", "subjects": []string{"Soltgame"}})
	if isErr || !strings.Contains(out, "Created idea p_") || strings.Contains(out, "discover_related") {
		t.Fatalf("create_post without a session project should not suggest discovery: %s", out)
	}
	pid := "p_" + strings.Fields(strings.SplitN(out, "p_", 2)[1])[0]
	post, err := e.st.GetPost(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	project := post.Subjects[0].ID
	_, topic := e.do("POST", "/api/subjects", e.userTok, map[string]any{"name": "Dungeon layout", "parents": []string{project}})
	if msg, failed := call("orient", map[string]any{"project": project}); failed ||
		!strings.Contains(msg, "read-only investigation sub-agent") || !strings.Contains(msg, "run one brief discover_related check") ||
		!strings.Contains(msg, "only names the work area") || !strings.Contains(msg, "Skip routine tasks") {
		t.Fatalf("project orientation missing research guidance: %s", msg)
	}
	for kind, nudge := range map[string]bool{"issue": true, "question": true, "summary": false, "conclusion": false} {
		args := map[string]any{"kind": kind, "title": "Nudge check " + kind, "subjects": []string{topic["id"].(string)}}
		if kind == "conclusion" {
			args["why"] = "test"
		}
		msg, failed := call("create_post", args)
		if failed {
			t.Fatalf("create_post %s: %s", kind, msg)
		}
		id := "p_" + strings.Fields(strings.SplitN(msg, "p_", 2)[1])[0]
		want := "run discover_related with id=" + id + " and record useful findings as a comment on " + id
		if strings.Contains(msg, want) != nudge {
			t.Fatalf("create_post %s nudge = %v, want %v: %s", kind, !nudge, nudge, msg)
		}
	}
	t.Run("cross-project research", func(t *testing.T) {
		_, other := e.do("POST", "/api/subjects", e.userTok, map[string]any{"name": "Orchard", "kind": "project"})
		_, child := e.do("POST", "/api/subjects", e.userTok, map[string]any{"name": "Harvest", "parents": []any{other["id"]}})
		create := func(title string, subjects ...any) string {
			code, res := e.do("POST", "/api/posts", e.userTok, map[string]any{"kind": "issue", "title": title, "subjects": subjects})
			if code != 201 {
				t.Fatalf("fixture: %d %v", code, res)
			}
			return res["post"].(map[string]any)["id"].(string)
		}
		seed := create("Orchid E932", topic["id"])
		create("E932 shared", project, child["id"])
		hit := create("Harvest failed", child["id"])
		e.do("POST", "/api/posts/"+hit+"/comments", e.userTok, map[string]any{"body": "E932 fixed by updating the importer"})
		_, solution := e.do("POST", "/api/posts", e.userTok, map[string]any{
			"kind": "decision", "title": "Upgrade importer", "why": "Confirmed by replay", "subjects": []any{child["id"]},
		})
		answer := solution["post"].(map[string]any)["id"].(string)
		e.do("POST", "/api/links", e.userTok, map[string]any{"src": answer, "rel": "answers", "dst": hit})
		for _, args := range []map[string]any{{"q": "unknownterm E932"}, {"id": seed, "budget": "512"}} {
			msg, failed := call("discover_related", args)
			if failed || len(msg) > 1536 || !strings.Contains(msg, hit) || !strings.Contains(msg, "Orchard") ||
				!strings.Contains(msg, "Recorded answer: "+answer) || !strings.Contains(msg, "Journal") ||
				strings.Contains(msg, "shared") || strings.Contains(msg, "("+seed+",") {
				t.Fatalf("discovery: %s", msg)
			}
			wantRecord := "on the post you are working on"
			if args["id"] != nil {
				wantRecord = "Record useful findings as one comment on " + seed
			}
			if !strings.Contains(msg, wantRecord) {
				t.Fatalf("discovery should say where to record findings: %s", msg)
			}
		}
		e.do("POST", "/api/links", e.userTok, map[string]any{"src": hit, "rel": "relates_to", "dst": seed})
		if msg, failed := call("discover_related", map[string]any{"id": seed}); failed || !strings.Contains(msg, "No matching posts") {
			t.Fatalf("already linked: %s", msg)
		}
		for _, body := range []string{"Orchid importer E947", "Wallpaper pattern E948", "Timeout E949", "Done"} {
			if code, _ := e.do("POST", "/api/posts/"+seed+"/comments", e.agentTok, map[string]any{"body": body}); code != 201 {
				t.Fatalf("journal setup: %d", code)
			}
		}
		for _, code := range []string{"E947", "E948", "E949"} {
			create(code, child["id"])
		}
		if msg, failed := call("discover_related", map[string]any{"id": seed}); failed ||
			!strings.Contains(msg, "E947") || !strings.Contains(msg, "E949") || strings.Contains(msg, "E948") {
			t.Fatalf("expected recent symptom and older relevant diagnosis: %s", msg)
		}
		if msg, failed := call("discover_related", map[string]any{"id": seed, "q": "E948"}); failed ||
			!strings.Contains(msg, "E948") || strings.Contains(msg, "E947") || strings.Contains(msg, "E949") {
			t.Fatalf("explicit query should skip journal expansion: %s", msg)
		}
		for i := range 4 {
			create(fmt.Sprintf("E934 incident %d", i), child["id"])
		}
		if msg, failed := call("discover_related", map[string]any{"q": "E934"}); failed ||
			strings.Count(msg, "E934 incident") != 3 || !strings.Contains(msg, "omitted") {
			t.Fatalf("result limit: %s", msg)
		}
		if msg, failed := call("discover_related", map[string]any{"q": "E934", "budget": "standard"}); failed ||
			strings.Count(msg, "E934 incident") != 4 || strings.Contains(msg, "omitted") || !strings.Contains(msg, "Matched 1/1: e934") {
			t.Fatalf("standard budget should show every lead with its matched terms: %s", msg)
		}
		for _, args := range []map[string]any{{}, {"q": "E932", "budget": "0"}} {
			if _, failed := call("discover_related", args); !failed {
				t.Fatalf("accepted %v", args)
			}
		}
	})
	if msg, failed := call("set_focus", map[string]any{"subject": topic["id"], "objective": "Review corridors"}); failed {
		t.Fatal(msg)
	}
	pin := "/api/subjects/" + project + "/pins/" + pid
	if code, _ := e.doRaw("PUT", pin, e.agentTok); code != 403 {
		t.Fatalf("agent pin: %d", code)
	}
	if code, _ := e.doRaw("PUT", pin, e.userTok); code != 204 {
		t.Fatalf("user pin: %d", code)
	}
	if msg, failed := call("orient", map[string]any{"project": project}); failed || !strings.Contains(msg, "Review corridors") || !strings.Contains(msg, "Shared pins") || !strings.Contains(msg, pid) {
		t.Fatalf("priorities: %s", msg)
	}
	if out, isErr := call("add_comment", map[string]any{"post_id": pid, "body": "Use wave function collapse."}); isErr {
		t.Errorf("add_comment: %s", out)
	}
	path := "/api/subjects/" + project + "/context?budget="
	for _, budget := range []string{"brief", "standard", "deep", "512"} {
		md, failed := call("get_context", map[string]any{"id": project, "budget": budget})
		code, body := e.doRaw("GET", path+budget, e.agentTok)
		if failed || code != 200 || body != md || !strings.Contains(md, "Review corridors") || !strings.Contains(md, "Shared pins") || strings.Count(md, "Procedural dungeons") != 1 {
			t.Fatalf("budget %s: MCP %q REST %d %q", budget, md, code, body)
		}
	}
	for _, bad := range []string{"", "-1", "511", "100001", "huge", "brief&format=json"} {
		if code, _ := e.doRaw("GET", path+bad, e.agentTok); code != 400 {
			t.Errorf("invalid budget %q: %d", bad, code)
		}
	}
	if _, failed := call("get_context", map[string]any{"id": pid, "budget": "brief"}); !failed {
		t.Error("accepted post budget")
	}
	if out, isErr := call("get_context", map[string]any{"id": pid, "trail": true}); isErr || !strings.Contains(out, "# Decision trail:") || !strings.Contains(out, pid) {
		t.Fatalf("decision trail: %s", out)
	}
	if out, isErr := call("get_context", map[string]any{"id": pid}); isErr || !strings.Contains(out, "wave function") {
		t.Errorf("get_context post: %s", out)
	}
	if out, isErr := call("update_post", map[string]any{"id": pid, "version": 1, "status": "rejected"}); !isErr || !strings.Contains(out, "reason") {
		t.Errorf("reject without reason should fail: %s", out)
	}
	if out, isErr := call("search", map[string]any{"q": "wave"}); isErr || !strings.Contains(out, pid) {
		t.Errorf("search: %s", out)
	}
	// Server-side validation of required args.
	if out, isErr := call("match_subjects", map[string]any{}); !isErr {
		t.Errorf("missing arg accepted: %s", out)
	}
}

// TestRules: only the user writes rules; agents get them first, in orient and in the MCP
// instructions of every new session.
func TestRules(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if code, r := e.do("POST", "/api/rules", e.agentTok, map[string]any{"body": "agents rule"}); code != 403 {
		t.Fatalf("agent creating a rule: %d %v", code, r)
	}
	code, r := e.do("POST", "/api/rules", e.userTok, map[string]any{"body": "Write posts in English, even when we talk Danish."})
	if code != 201 {
		t.Fatalf("create rule: %d %v", code, r)
	}
	id := r["id"].(string)
	if code, r := e.do("POST", "/api/rules", e.userTok, map[string]any{"body": strings.Repeat("word ", 81)}); code != 422 {
		t.Errorf("long rule: %d %v", code, r)
	}
	if code, _ := e.do("PATCH", "/api/rules/"+id, e.agentTok, map[string]any{"body": "x"}); code != 403 {
		t.Errorf("agent editing a rule: %d", code)
	}
	if code, r := e.do("PATCH", "/api/rules/"+id, e.userTok, map[string]any{"body": "Write posts in English."}); code != 200 || r["body"] != "Write posts in English." {
		t.Errorf("edit rule: %d %v", code, r)
	}
	_, o := e.do("GET", "/api/orient", e.agentTok, nil)
	if rules, _ := o["user_rules"].([]any); len(rules) != 1 {
		t.Errorf("orient rules: %v", o["user_rules"])
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: e.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerRT{e.agentTok}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	ins := cs.InitializeResult().Instructions
	if !strings.HasPrefix(ins, "## The user's rules") || !strings.Contains(ins, "- Write posts in English.") || !strings.Contains(ins, "checkpoint rule") {
		t.Errorf("instructions should start with the rules, then the guide:\n%.300s", ins)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "orient", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if txt := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(txt, "Write posts in English.") {
		t.Errorf("orient markdown lacks the rule:\n%s", txt)
	}
	if code, _ := e.do("DELETE", "/api/rules/"+id, e.agentTok, nil); code != 403 {
		t.Errorf("agent deleting a rule: %d", code)
	}
	if code, _ := e.do("DELETE", "/api/rules/"+id, e.userTok, nil); code != 204 {
		t.Errorf("delete rule: %d", code)
	}
}

// TestProjectRules: project rules and setup reach agents through orient(project), after the
// user's global rules, and stay out of other projects and the MCP server instructions.
func TestProjectRules(t *testing.T) {
	e := setup(t)
	_, p := e.do("POST", "/api/subjects", e.agentTok, map[string]any{"name": "Soltgame", "kind": "project"})
	_, other := e.do("POST", "/api/subjects", e.agentTok, map[string]any{"name": "Rustapp", "kind": "project"})
	_, topic := e.do("POST", "/api/subjects", e.agentTok, map[string]any{"name": "Pathfinding"})
	pid := p["id"].(string)
	e.do("POST", "/api/rules", e.userTok, map[string]any{"body": "Global: write in English."})
	if code, r := e.do("POST", "/api/rules", e.userTok, map[string]any{"body": "Record facts with the commit.", "project": pid}); code != 201 || r["section"] != "rule" || r["project"] != pid {
		t.Fatalf("project rule: %d %v", code, r)
	}
	if code, r := e.do("POST", "/api/rules", e.userTok, map[string]any{"body": "Runs in Docker via ./mind.sh.", "project": "Soltgame", "section": "setup"}); code != 201 {
		t.Fatalf("setup by project name: %d %v", code, r)
	}
	for _, bad := range []map[string]any{
		{"body": "x", "section": "setup"},                     // setup needs a project
		{"body": "x", "project": topic["id"]},                 // not a project
		{"body": "x", "project": pid, "section": "elsewhere"}, // unknown section
	} {
		if code, r := e.do("POST", "/api/rules", e.userTok, bad); code != 400 {
			t.Errorf("%v: %d %v", bad, code, r)
		}
	}
	if code, _ := e.do("POST", "/api/rules", e.agentTok, map[string]any{"body": "x", "project": pid}); code != 403 {
		t.Errorf("agent creating a project rule: %d", code)
	}
	if _, raw := e.doRaw("GET", "/api/rules", e.userTok); strings.Contains(raw, "commit") {
		t.Errorf("global list includes project rules: %s", raw)
	}
	if _, raw := e.doRaw("GET", "/api/rules?project="+pid, e.userTok); !strings.Contains(raw, "commit") || !strings.Contains(raw, "Docker") {
		t.Errorf("project list: %s", raw)
	}
	ctx := context.Background()
	o, err := e.st.Orient(ctx, model.Author{ID: "a_x"}, pid)
	if err != nil {
		t.Fatal(err)
	}
	md := o.Markdown()
	g, r, s := strings.Index(md, "Global: write"), strings.Index(md, "## Rules for project Soltgame"), strings.Index(md, "## Setup for project Soltgame")
	if g < 0 || r < g || s < r || !strings.Contains(md, "Runs in Docker") {
		t.Errorf("orient order should be global, project rules, setup:\n%s", md)
	}
	if o2, _ := e.st.Orient(ctx, model.Author{ID: "a_x"}, other["id"].(string)); strings.Contains(o2.Markdown(), "commit") {
		t.Errorf("another project's orient shows Soltgame rules")
	}
	if ins := e.st.Instructions(ctx); strings.Contains(ins, "commit") {
		t.Errorf("project rules leaked into the MCP server instructions")
	}
}
