// Package api serves the REST API, the MCP endpoint and the web UI.
package api

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"mind/internal/config"
	"mind/internal/files"
	"mind/internal/guide"
	"mind/internal/model"
	"mind/internal/store"
)

type ctxKey struct{}

// AuthorFrom returns the authenticated author stored in ctx by the auth middleware.
func AuthorFrom(ctx context.Context) (model.Author, bool) {
	a, ok := ctx.Value(ctxKey{}).(model.Author)
	return a, ok
}

type Server struct {
	st    *store.Store
	files *files.Store
	cfg   config.Config
	log   *slog.Logger
}

// New builds the full HTTP handler. mcp is mounted at /mcp (it does its own auth); web is the UI.
func New(st *store.Store, fstore *files.Store, cfg config.Config, mcp http.Handler, web fs.FS, log *slog.Logger) http.Handler {
	s := &Server{st: st, files: fstore, cfg: cfg, log: log}
	api := http.NewServeMux()
	route := func(pattern string, h func(http.ResponseWriter, *http.Request, model.Author) error) {
		api.HandleFunc(pattern, s.wrap(h))
	}
	route("GET /api/me", s.me)
	route("PUT /api/subjects/{id}/focus", s.setFocus)
	route("PUT /api/subjects/{id}/pins/{post}", s.setPin)
	route("DELETE /api/subjects/{id}/pins/{post}", s.setPin)
	route("GET /api/me/favorites", s.favorites)
	route("GET /api/me/filters", s.filterPresets)
	route("PUT /api/me/filters", s.filterPresets)
	route("DELETE /api/me/filters", s.filterPresets)
	route("PUT /api/me/favorites/{id}", s.setFavorite)
	route("DELETE /api/me/favorites/{id}", s.setFavorite)
	route("GET /api/instructions", s.instructions)
	route("GET /api/orient", s.orient)
	route("GET /api/subjects", s.listSubjects)
	route("POST /api/subjects", s.createSubject)
	route("GET /api/subjects/match", s.matchSubjects)
	route("POST /api/subjects/merge", s.mergeSubjects)
	route("GET /api/subjects/{id}", s.getSubject)
	route("PATCH /api/subjects/{id}", s.updateSubject)
	route("DELETE /api/subjects/{id}", s.deleteSubject)
	route("GET /api/subjects/{id}/context", s.subjectContext)
	route("GET /api/posts", s.listPosts)
	route("POST /api/posts", s.createPost)
	route("GET /api/posts/{id}", s.getPost)
	route("PATCH /api/posts/{id}", s.updatePost)
	route("DELETE /api/posts/{id}", s.deletePost)
	route("GET /api/posts/{id}/revisions", s.revisions)
	route("GET /api/posts/{id}/comments", s.listComments)
	route("POST /api/posts/{id}/comments", s.addComment)
	route("POST /api/comments/{id}/promote", s.promote)
	route("POST /api/links", s.link)
	route("DELETE /api/links", s.unlink)
	route("GET /api/search", s.search)
	route("GET /api/activity", s.activity)
	route("POST /api/activity", s.activity)
	route("GET /api/graph", s.graph)
	route("GET /api/rules", s.listRules)
	route("POST /api/rules", s.createRule)
	route("PATCH /api/rules/{id}", s.updateRule)
	route("DELETE /api/rules/{id}", s.deleteRule)
	route("POST /api/files", s.uploadFile)
	route("GET /api/files/{name}", s.getFile)
	route("POST /api/files/{name}/frames", s.uploadFrames)
	route("/api/", func(http.ResponseWriter, *http.Request, model.Author) error {
		return &store.Error{Code: store.CodeNotFound, Message: "no such endpoint; see GET /api/instructions"}
	})

	root := http.NewServeMux()
	root.Handle("/api/", s.requireAuth(api))
	if mcp != nil {
		root.Handle("/mcp", mcp)
	}
	static := http.FileServerFS(web)
	root.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob:; connect-src 'self'; worker-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if isUIRoute(r.URL.Path) {
			http.ServeFileFS(w, r, web, "index.html")
			return
		}
		static.ServeHTTP(w, r)
	}))
	return s.hostGuard(root)
}

// uiRoute matches the UI's own routes: the open item is in the path (/p_…, /s_…, /center, /reviews), so the
// browser's back and forward buttons move between items. They all serve the single page.
var uiRoute = regexp.MustCompile(`^/(?:[ps]_[0-9a-z]+|center|reviews)$`)

func isUIRoute(path string) bool { return uiRoute.MatchString(path) }

// ---- middleware ----

// hostGuard rejects requests whose Host or Origin isn't this server (DNS-rebinding protection).
func (s *Server) hostGuard(next http.Handler) http.Handler {
	hosts := map[string]bool{"localhost": true, "127.0.0.1": true, "::1": true}
	for _, h := range s.cfg.Server.AllowedHosts {
		hosts[strings.ToLower(h)] = true
	}
	if !s.cfg.Server.IsLoopback() {
		b := s.cfg.Server.Bind
		if b == "0.0.0.0" || b == "::" || b == "" {
			if addrs, err := net.InterfaceAddrs(); err == nil {
				for _, a := range addrs {
					if ipn, ok := a.(*net.IPNet); ok {
						hosts[ipn.IP.String()] = true
					}
				}
			}
		} else {
			hosts[strings.ToLower(b)] = true
		}
	}
	origins := map[string]bool{}
	for _, o := range s.cfg.Server.AllowedOrigins {
		origins[strings.TrimRight(o, "/")] = true
	}
	hostOK := func(hostport string) bool {
		h, _, err := net.SplitHostPort(hostport)
		if err != nil {
			h = hostport
		}
		return hosts[strings.ToLower(strings.Trim(h, "[]"))]
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostOK(r.Host) {
			writeErr(w, http.StatusForbidden, &store.Error{Code: store.CodeForbidden, Message: "host not allowed; add it to server.allowed_hosts in mind.toml"})
			return
		}
		if o := r.Header.Get("Origin"); o != "" && !origins[o] {
			u, err := url.Parse(o)
			if err != nil || !hostOK(u.Host) || u.Host != r.Host {
				writeErr(w, http.StatusForbidden, &store.Error{Code: store.CodeForbidden, Message: "cross-origin request refused"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func bearer(r *http.Request) string {
	f := strings.Fields(r.Header.Get("Authorization"))
	if len(f) == 2 && strings.EqualFold(f[0], "bearer") {
		return f[1]
	}
	return ""
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := bearer(r)
		if tok == "" {
			writeErr(w, http.StatusUnauthorized, &store.Error{Code: store.CodeUnauthorized, Message: "missing Authorization: Bearer <token>"})
			return
		}
		a, err := s.st.AuthorByToken(r.Context(), tok)
		if err != nil {
			s.fail(w, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, a)))
	})
}

func (s *Server) wrap(h func(http.ResponseWriter, *http.Request, model.Author) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, _ := AuthorFrom(r.Context())
		if err := h(w, r, a); err != nil {
			s.fail(w, err)
		}
	}
}

// ---- helpers ----

func StatusFor(code string) int {
	switch code {
	case store.CodeNotFound:
		return http.StatusNotFound
	case store.CodeInvalid:
		return http.StatusBadRequest
	case store.CodeTooLong:
		return http.StatusUnprocessableEntity
	case store.CodeDuplicate, store.CodeVersion, store.CodeConflict:
		return http.StatusConflict
	case store.CodeForbidden:
		return http.StatusForbidden
	case store.CodeUnauthorized:
		return http.StatusUnauthorized
	}
	return http.StatusInternalServerError
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	if e, ok := store.AsError(err); ok {
		writeErr(w, StatusFor(e.Code), e)
		return
	}
	s.log.Error("request failed", "err", err)
	writeErr(w, http.StatusInternalServerError, &store.Error{Code: "internal", Message: "internal error"})
}

func writeErr(w http.ResponseWriter, status int, e *store.Error) { writeJSON(w, status, e) }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return &store.Error{Code: store.CodeInvalid, Message: "bad JSON body: " + err.Error()}
	}
	return nil
}

// ParseSince accepts RFC3339, a date (2026-11-01), or a lookback like 24h / 7d.
func ParseSince(v string) (time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, nil
	}
	if strings.HasSuffix(v, "d") {
		if n, err := strconv.Atoi(strings.TrimSuffix(v, "d")); err == nil {
			return time.Now().Add(-time.Duration(n) * 24 * time.Hour), nil
		}
	}
	if d, err := time.ParseDuration(v); err == nil {
		return time.Now().Add(-d), nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t, nil
		}
	}
	return time.Time{}, &store.Error{Code: store.CodeInvalid, Message: "since must be RFC3339, YYYY-MM-DD, or a lookback like 24h or 7d"}
}

func (s *Server) postFilter(r *http.Request) (store.PostFilter, error) {
	q := r.URL.Query()
	f := store.PostFilter{Kind: q.Get("kind"), Status: q.Get("status"), Subject: q.Get("subject")}
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	if a := q.Get("author"); a != "" {
		if model.TypeOf(a) == model.TypeAuthor {
			f.AuthorID = a
		} else {
			au, err := s.st.AuthorByName(r.Context(), a)
			if err != nil {
				return f, err
			}
			f.AuthorID = au.ID
		}
	}
	var err error
	f.Since, err = ParseSince(q.Get("since"))
	return f, err
}

// ---- handlers ----

func (s *Server) me(w http.ResponseWriter, r *http.Request, a model.Author) error {
	limits := map[string][2]int{}
	for _, k := range []struct{ name, what, kind string }{{"comment", "comment", ""}, {"post", "post", ""}, {"summary", "post", model.KindSummary}} {
		soft, hard := s.st.WordLimits(k.what, k.kind, a.IsHuman)
		limits[k.name] = [2]int{soft, hard}
	}
	writeJSON(w, 200, struct {
		model.Author
		WordLimits map[string][2]int `json:"word_limits"` // [soft, hard] for this author
	}{a, limits})
	return nil
}

func (s *Server) setFocus(w http.ResponseWriter, r *http.Request, a model.Author) error {
	var in store.FocusInput
	if err := decode(r, &in); err != nil {
		return err
	}
	if err := s.st.SetFocus(r.Context(), a, r.PathValue("id"), in); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) setPin(w http.ResponseWriter, r *http.Request, a model.Author) error {
	if err := s.st.SetPin(r.Context(), a, r.PathValue("id"), r.PathValue("post"), r.Method == http.MethodPut); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) filterPresets(w http.ResponseWriter, r *http.Request, a model.Author) error {
	if r.Method == http.MethodGet {
		presets, err := s.st.FilterPresets(r.Context(), a)
		if err != nil {
			return err
		}
		writeJSON(w, 200, presets)
		return nil
	}
	p := store.FilterPreset{Name: r.URL.Query().Get("name")}
	if r.Method == http.MethodPut {
		if err := decode(r, &p); err != nil {
			return err
		}
	}
	if err := s.st.SetFilterPreset(r.Context(), a, p, r.Method == http.MethodPut); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) favorites(w http.ResponseWriter, r *http.Request, a model.Author) error {
	refs, err := s.st.Favorites(r.Context(), a)
	if err != nil {
		return err
	}
	writeJSON(w, 200, refs)
	return nil
}

func (s *Server) setFavorite(w http.ResponseWriter, r *http.Request, a model.Author) error {
	if err := s.st.SetFavorite(r.Context(), a, r.PathValue("id"), r.Method == http.MethodPut); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) instructions(w http.ResponseWriter, r *http.Request, a model.Author) error {
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	if r.URL.Query().Get("builtin") == "1" { // the guide alone, as shown on the Center
		io.WriteString(w, guide.Agent)
		return nil
	}
	io.WriteString(w, s.st.Instructions(r.Context()))
	return nil
}

func (s *Server) listRules(w http.ResponseWriter, r *http.Request, a model.Author) error {
	rs, err := s.st.ListRules(r.Context(), r.URL.Query().Get("project"))
	if err != nil {
		return err
	}
	writeJSON(w, 200, rs)
	return nil
}

func (s *Server) createRule(w http.ResponseWriter, r *http.Request, a model.Author) error {
	var in store.RuleInput
	if err := decode(r, &in); err != nil {
		return err
	}
	rule, err := s.st.CreateRule(r.Context(), a, in)
	if err != nil {
		return err
	}
	writeJSON(w, 201, rule)
	return nil
}

func (s *Server) updateRule(w http.ResponseWriter, r *http.Request, a model.Author) error {
	var in struct {
		Body string `json:"body"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	rule, err := s.st.UpdateRule(r.Context(), a, r.PathValue("id"), in.Body)
	if err != nil {
		return err
	}
	writeJSON(w, 200, rule)
	return nil
}

func (s *Server) deleteRule(w http.ResponseWriter, r *http.Request, a model.Author) error {
	if err := s.st.DeleteRule(r.Context(), a, r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) orient(w http.ResponseWriter, r *http.Request, a model.Author) error {
	o, err := s.st.Orient(r.Context(), a, r.URL.Query().Get("project"))
	if err != nil {
		return err
	}
	if r.URL.Query().Get("format") == "md" {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		io.WriteString(w, o.Markdown())
		return nil
	}
	writeJSON(w, 200, o)
	return nil
}

func (s *Server) listSubjects(w http.ResponseWriter, r *http.Request, a model.Author) error {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	list, err := s.st.ListSubjects(r.Context(), store.SubjectFilter{Kind: q.Get("kind"), Q: q.Get("q"), Flagged: q.Get("flagged") == "true", Limit: limit})
	if err != nil {
		return err
	}
	writeJSON(w, 200, list)
	return nil
}

func (s *Server) createSubject(w http.ResponseWriter, r *http.Request, a model.Author) error {
	var in store.CreateSubjectInput
	if err := decode(r, &in); err != nil {
		return err
	}
	sj, err := s.st.CreateSubject(r.Context(), a, in)
	if err != nil {
		return err
	}
	writeJSON(w, 201, sj)
	return nil
}

func (s *Server) matchSubjects(w http.ResponseWriter, r *http.Request, a model.Author) error {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	c, err := s.st.MatchSubjects(r.Context(), r.URL.Query().Get("q"), limit)
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"candidates": c, "strong_match_threshold": store.StrongMatch})
	return nil
}

func (s *Server) mergeSubjects(w http.ResponseWriter, r *http.Request, a model.Author) error {
	var in struct {
		Source string `json:"source"`
		Target string `json:"target"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	sj, err := s.st.MergeSubjects(r.Context(), a, in.Source, in.Target)
	if err != nil {
		return err
	}
	writeJSON(w, 200, sj)
	return nil
}

func (s *Server) getSubject(w http.ResponseWriter, r *http.Request, a model.Author) error {
	sj, err := s.st.GetSubject(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	kids, err := s.st.Children(r.Context(), sj.ID)
	if err != nil {
		return err
	}
	rel, err := s.st.RelatedSubjects(r.Context(), sj.ID)
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"subject": sj, "children": kids, "related": rel})
	return nil
}

func (s *Server) updateSubject(w http.ResponseWriter, r *http.Request, a model.Author) error {
	var in store.UpdateSubjectInput
	if err := decode(r, &in); err != nil {
		return err
	}
	sj, err := s.st.UpdateSubject(r.Context(), a, r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, 200, sj)
	return nil
}

func (s *Server) deleteSubject(w http.ResponseWriter, r *http.Request, a model.Author) error {
	if err := s.st.DeleteSubject(r.Context(), a, r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) subjectContext(w http.ResponseWriter, r *http.Request, a model.Author) error {
	q := r.URL.Query()
	var budget store.ContextBudget
	if q.Has("budget") {
		if len(q["budget"]) != 1 || (q.Has("format") && q.Get("format") != "md") {
			return &store.Error{Code: store.CodeInvalid, Message: "provide one budget and use format=md or omit format"}
		}
		value, err := store.ParseContextBudget(q.Get("budget"))
		if err != nil {
			return err
		}
		budget = value
	}
	per, _ := strconv.Atoi(q.Get("per_section"))
	since, err := ParseSince(q.Get("since"))
	if err != nil {
		return err
	}
	b, err := s.st.ContextBundle(r.Context(), r.PathValue("id"), store.ContextOptions{
		FromOther:  q.Get("from_other") == "true",
		PerSection: per, All: q.Get("all") == "true", Since: since,
		SplitClosed: q.Get("split_closed") == "true", NoComments: q.Get("comments") == "false",
	})
	if err != nil {
		return err
	}
	if budget != 0 || q.Get("format") == "md" {
		md, err := b.WithBudget(budget)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		io.WriteString(w, md)
		return nil
	}
	writeJSON(w, 200, b)
	return nil
}

func (s *Server) listPosts(w http.ResponseWriter, r *http.Request, a model.Author) error {
	f, err := s.postFilter(r)
	if err != nil {
		return err
	}
	list, err := s.st.ListPosts(r.Context(), f)
	if err != nil {
		return err
	}
	writeJSON(w, 200, list)
	return nil
}

func (s *Server) createPost(w http.ResponseWriter, r *http.Request, a model.Author) error {
	var in store.CreatePostInput
	if err := decode(r, &in); err != nil {
		return err
	}
	res, err := s.st.CreatePost(r.Context(), a, in)
	if err != nil {
		return err
	}
	writeJSON(w, 201, res)
	return nil
}

func (s *Server) getPost(w http.ResponseWriter, r *http.Request, a model.Author) error {
	ctx := r.Context()
	id := r.PathValue("id")
	if r.URL.Query().Get("trail") == "true" && r.URL.Query().Get("format") != "md" {
		trail, err := s.st.PostTrail(ctx, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, trail)
		return nil
	}
	if r.URL.Query().Get("format") == "md" {
		render := s.st.PostContext
		if r.URL.Query().Get("trail") == "true" {
			render = s.st.DecisionTrail
		}
		md, err := render(ctx, id)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		io.WriteString(w, md)
		return nil
	}
	p, err := s.st.GetPost(ctx, id)
	if err != nil {
		return err
	}
	links, err := s.st.LinksOf(ctx, id)
	if err != nil {
		return err
	}
	cs, err := s.st.Comments(ctx, id, 0)
	if err != nil {
		return err
	}
	data := map[string]any{"post": p, "links": links, "comments": cs}
	if a.IsHuman {
		saved, err := s.st.IsFavorite(ctx, a, id)
		if err != nil {
			return err
		}
		data["favorite"] = saved
	}
	writeJSON(w, 200, data)
	return nil
}

func (s *Server) updatePost(w http.ResponseWriter, r *http.Request, a model.Author) error {
	var in store.UpdatePostInput
	if err := decode(r, &in); err != nil {
		return err
	}
	res, err := s.st.UpdatePost(r.Context(), a, r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, 200, res)
	return nil
}

func (s *Server) deletePost(w http.ResponseWriter, r *http.Request, a model.Author) error {
	if err := s.st.DeletePost(r.Context(), a, r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) revisions(w http.ResponseWriter, r *http.Request, a model.Author) error {
	revs, err := s.st.Revisions(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, 200, revs)
	return nil
}

func (s *Server) listComments(w http.ResponseWriter, r *http.Request, a model.Author) error {
	cs, err := s.st.Comments(r.Context(), r.PathValue("id"), 0)
	if err != nil {
		return err
	}
	writeJSON(w, 200, cs)
	return nil
}

func (s *Server) addComment(w http.ResponseWriter, r *http.Request, a model.Author) error {
	var in struct {
		Body         string `json:"body"`
		PostedAsUser bool   `json:"posted_as_user,omitempty"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	res, err := s.st.AddComment(r.Context(), a, r.PathValue("id"), in.Body, in.PostedAsUser)
	if err != nil {
		return err
	}
	writeJSON(w, 201, res)
	return nil
}

func (s *Server) promote(w http.ResponseWriter, r *http.Request, a model.Author) error {
	var in store.PromoteInput
	if err := decode(r, &in); err != nil {
		return err
	}
	res, err := s.st.PromoteComment(r.Context(), a, r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, 201, res)
	return nil
}

func (s *Server) link(w http.ResponseWriter, r *http.Request, a model.Author) error {
	var in store.LinkInput
	if err := decode(r, &in); err != nil {
		return err
	}
	l, err := s.st.Link(r.Context(), a, in)
	if err != nil {
		return err
	}
	writeJSON(w, 201, l)
	return nil
}

func (s *Server) unlink(w http.ResponseWriter, r *http.Request, a model.Author) error {
	var in store.LinkInput
	if err := decode(r, &in); err != nil {
		return err
	}
	if err := s.st.Unlink(r.Context(), in.Src, in.Rel, in.Dst); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) search(w http.ResponseWriter, r *http.Request, a model.Author) error {
	f, err := s.postFilter(r)
	if err != nil {
		return err
	}
	hits, err := s.st.Search(r.Context(), r.URL.Query().Get("q"), f)
	if err != nil {
		return err
	}
	writeJSON(w, 200, hits)
	return nil
}

func (s *Server) activity(w http.ResponseWriter, r *http.Request, a model.Author) error {
	since, err := ParseSince(r.URL.Query().Get("since"))
	if err != nil {
		return err
	}
	if since.IsZero() {
		since = time.Now().Add(-7 * 24 * time.Hour)
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	var filters store.ActivityFilters
	if r.Method == http.MethodPost {
		if err := decode(r, &filters); err != nil {
			return err
		}
	}
	items, err := s.st.Activity(r.Context(), since, limit, filters)
	if err != nil {
		return err
	}
	writeJSON(w, 200, items)
	return nil
}

func (s *Server) graph(w http.ResponseWriter, r *http.Request, a model.Author) error {
	g, err := s.st.Graph(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, 200, g)
	return nil
}

// ---- files ----

// uploadFile stores the raw request body (an image or webm video). ?name= is the display name
// used in the returned markdown.
func (s *Server) uploadFile(w http.ResponseWriter, r *http.Request, a model.Author) error {
	r.Body = http.MaxBytesReader(w, r.Body, s.files.MaxBytes())
	info, err := s.files.Save(r.Body, r.URL.Query().Get("name"))
	if err != nil {
		return err
	}
	writeJSON(w, 201, info)
	return nil
}

// getFile serves a stored file. Names are content hashes, so a file never changes: it can be
// cached for good. Range requests work (video seeking).
func (s *Server) getFile(w http.ResponseWriter, r *http.Request, a model.Author) error {
	f, mime, mod, err := s.files.Open(r.PathValue("name"))
	if err != nil {
		return err
	}
	defer f.Close()
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Content-Disposition", "inline")
	http.ServeContent(w, r, "", mod, f)
	return nil
}

// uploadFrames stores a video's frames sheet (a JPEG the UI makes on upload).
func (s *Server) uploadFrames(w http.ResponseWriter, r *http.Request, a model.Author) error {
	if err := s.files.SaveFrames(r.PathValue("name"), r.Body); err != nil {
		return err
	}
	info, err := s.files.Stat(r.PathValue("name"), "")
	if err != nil {
		return err
	}
	writeJSON(w, 201, info)
	return nil
}
