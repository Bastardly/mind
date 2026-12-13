# 03 · REST API

Base `http://127.0.0.1:5179/api`. Every call needs `Authorization: Bearer <token>`. Errors look like `{"error": "...", "code": "...", "details": {...}}`.

| Endpoint | Purpose | Status |
|----------|---------|--------|
| `GET /me` | Who am I (author) | ✅ |
| `GET /instructions` | The user's rules, then the agent guide (markdown). `?builtin=1`: the guide alone | ✅ |
| `GET /orient` | The user's rules, projects, active subjects, open questions and issues | ✅ |
| `GET/POST /rules`, `PATCH/DELETE /rules/{id}` | The user's rules for agents. Anyone reads; only the user writes (403 for agents). `GET ?project=s_…` lists a project's rules and setup; `POST` takes `project` and `section` (`rule`\|`setup`) | ✅ |
| `GET/POST /subjects` | List / create (409 + candidates on a duplicate) | ✅ |
| `GET /subjects/match?q=` | Top subject candidates | ✅ |
| `GET/PATCH/DELETE /subjects/{id}` | Read / edit (aliases, parents) / delete (human only, refused if posts would be left with no subject) | ✅ |
| `POST /subjects/merge` | Merge a source subject into a target | ✅ |
| `GET /subjects/{id}/context?format=md\|json` | Ranked context bundle | ✅ |
| `GET/POST /posts` | List with filters / create | ✅ |
| `GET/PATCH/DELETE /posts/{id}` | Read / edit (version required) / delete (human only) | ✅ |
| `GET /posts/{id}/revisions` | Edit history | ✅ |
| `GET/POST /posts/{id}/comments` | Journal | ✅ |
| `POST /comments/{id}/promote` | Comment → post | ✅ |
| `POST/DELETE /links` | Typed links | ✅ |
| `GET /search?q=&kind=&author=&subject=&status=&since=` | Searches posts, comments and subjects | ✅ |
| `GET /activity?since=` | Recent writes | ✅ |
| `GET /graph` | Nodes + edges + authors for the galaxy | ✅ |
