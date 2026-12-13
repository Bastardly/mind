package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 90, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// upload POSTs raw bytes to path and returns the status and decoded JSON.
func (e *env) upload(path, tok string, body []byte) (int, map[string]any) {
	e.t.Helper()
	req, _ := http.NewRequest("POST", e.srv.URL+path, bytes.NewReader(body))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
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

func TestFiles(t *testing.T) {
	e := setup(t)
	small := pngBytes(t, 40, 30)
	code, info := e.upload("/api/files?name=bug%20shot.png", e.agentTok, small)
	if code != 201 || info["mime"] != "image/png" || !strings.HasSuffix(info["name"].(string), ".png") {
		t.Fatalf("upload png: %d %v", code, info)
	}
	name := info["name"].(string)
	if info["markdown"] != "![bug shot.png](/api/files/"+name+")" {
		t.Errorf("markdown: %v", info["markdown"])
	}
	if code, again := e.upload("/api/files", e.userTok, small); code != 201 || again["name"] != name {
		t.Errorf("same bytes should give the same file: %d %v", code, again)
	}
	if code, _ := e.upload("/api/files", "", small); code != 401 {
		t.Errorf("upload without token: %d", code)
	}
	for what, body := range map[string][]byte{
		"svg":   []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		"text":  []byte("hello"),
		"empty": nil,
	} {
		if code, r := e.upload("/api/files", e.agentTok, body); code != 400 {
			t.Errorf("%s accepted: %d %v", what, code, r)
		}
	}
	if code, r := e.upload("/api/files", e.agentTok, append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 2<<20)...)); code != 422 {
		t.Errorf("over the size limit: %d %v", code, r)
	}

	// Serving: auth required, right type, cacheable, range requests.
	if code, _ := e.do("GET", "/api/files/"+name, "", nil); code != 401 {
		t.Errorf("download without token: %d", code)
	}
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/files/"+name, nil)
	req.Header.Set("Authorization", "Bearer "+e.userTok)
	req.Header.Set("Range", "bytes=0-7")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 206 || !bytes.Equal(got, small[:8]) || res.Header.Get("Content-Type") != "image/png" || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("range download: %d %q %v", res.StatusCode, got, res.Header)
	}
	missing := strings.Repeat("ab", 32) + ".png"
	if code, r := e.do("GET", "/api/files/"+missing, e.userTok, nil); code != 404 || !strings.Contains(r["error"].(string), "404 File Not Found") {
		t.Errorf("missing file: %d %v", code, r)
	}
	if code, _ := e.do("GET", "/api/files/..%2fmind.db", e.userTok, nil); code != 404 {
		t.Errorf("path traversal: %d", code)
	}

	// Video, and its frames sheet.
	clip, err := os.ReadFile("testdata/clip.webm")
	if err != nil {
		t.Fatal(err)
	}
	code, vinfo := e.upload("/api/files?name=repro.webm", e.userTok, clip)
	if code != 201 || vinfo["mime"] != "video/webm" {
		t.Fatalf("upload webm: %d %v", code, vinfo)
	}
	vname := vinfo["name"].(string)
	var sheet bytes.Buffer
	jpeg.Encode(&sheet, image.NewRGBA(image.Rect(0, 0, 60, 40)), nil)
	if code, r := e.upload("/api/files/"+name+"/frames", e.userTok, sheet.Bytes()); code != 400 {
		t.Errorf("frames on an image: %d %v", code, r)
	}
	if code, r := e.upload("/api/files/"+vname+"/frames", e.userTok, small); code != 400 {
		t.Errorf("png frames sheet: %d %v", code, r)
	}
	if code, r := e.upload("/api/files/"+vname+"/frames", e.userTok, sheet.Bytes()); code != 201 || r["frames"] == nil {
		t.Errorf("frames: %d %v", code, r)
	}

	// Agents see the attachments of a post and its journal through MCP.
	big := pngBytes(t, 2400, 600)
	_, binfo := e.upload("/api/files?name=wide", e.agentTok, big)
	_, s := e.do("POST", "/api/subjects", e.agentTok, map[string]any{"name": "Bugs"})
	_, p := e.do("POST", "/api/posts", e.agentTok, map[string]any{"kind": "issue", "title": "Crash on load", "subjects": []string{s["id"].(string)},
		"body": "See " + info["markdown"].(string) + " and " + binfo["markdown"].(string)})
	pid := p["post"].(map[string]any)["id"].(string)
	e.do("POST", "/api/posts/"+pid+"/comments", e.agentTok, map[string]any{"body": "Video: " + vinfo["markdown"].(string) + " old: ![gone](/api/files/" + missing + ")"})

	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: e.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerRT{e.agentTok}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	r, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_context", Arguments: map[string]any{"id": pid}})
	if err != nil || r.IsError {
		t.Fatalf("get_context: %v %v", err, r)
	}
	var texts []string
	var images []*mcp.ImageContent
	for _, c := range r.Content {
		switch c := c.(type) {
		case *mcp.TextContent:
			texts = append(texts, c.Text)
		case *mcp.ImageContent:
			images = append(images, c)
		}
	}
	all := strings.Join(texts, "\n")
	if len(images) != 3 || !strings.Contains(all, "## Attachments (4)") || !strings.Contains(all, "404 File Not Found") || !strings.Contains(all, "sheet of frames") {
		t.Fatalf("attachments: %d images\n%s", len(images), all)
	}
	if !bytes.Equal(images[0].Data, small) {
		t.Error("small image should be sent as is")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(images[1].Data))
	if err != nil || cfg.Width != 1568 || cfg.Height != 392 || !strings.Contains(all, "shown scaled to 1568×392") {
		t.Errorf("big image should be scaled to fit 1568: %v %+v\n%s", err, cfg, all)
	}
	if images[2].MIMEType != "image/jpeg" {
		t.Errorf("video should show its frames sheet: %s", images[2].MIMEType)
	}

	for _, ref := range []string{binfo["url"].(string), binfo["hash"].(string), binfo["markdown"].(string)} {
		r, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_file", Arguments: map[string]any{"file": ref}})
		if err != nil || r.IsError || len(r.Content) != 2 {
			t.Errorf("get_file %s: %v %+v", ref, err, r)
		}
	}
	r, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_file", Arguments: map[string]any{"file": missing}})
	if !r.IsError || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, "404 File Not Found") {
		t.Errorf("get_file missing: %+v", r.Content[0])
	}
}
