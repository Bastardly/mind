package files

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif" // decoder, registered with image.Decode
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // decoder, registered with image.Decode
)

// Agent-facing image limits. Vision models downscale anything larger anyway, so sending more
// only costs tokens and transfer: keep the long edge and the encoded size modest.
const (
	agentMaxEdge  = 1568
	agentMaxBytes = 1 << 20
)

// AgentView is what an agent is shown for a file: an image to look at (possibly scaled down)
// and a line of text describing it.
type AgentView struct {
	Info  Info
	Image []byte // nil when there's nothing to show (e.g. a video with no frames sheet)
	MIME  string
	Note  string
}

// ForAgent prepares a stored file for an agent. Images are scaled down to fit agentMaxEdge and
// re-encoded when over agentMaxBytes. A video shows its frames sheet, when the UI made one.
func (s *Store) ForAgent(name, alt string) (AgentView, error) {
	info, err := s.Stat(name, alt)
	if err != nil {
		return AgentView{}, err
	}
	v := AgentView{Info: info}
	path := filepath.Join(s.dir, name)
	if info.IsVideo() {
		v.Note = fmt.Sprintf("video %s (%s, %s).", name, info.MIME, size(info.Size))
		if info.Frames == "" {
			v.Note += " No frames sheet was made for it, so it can't be shown; ask the user what it shows."
			return v, nil
		}
		b, err := os.ReadFile(filepath.Join(s.dir, info.Hash+".frames.jpg"))
		if err != nil {
			return v, nil
		}
		v.Image, v.MIME = b, "image/jpeg"
		v.Note += " Shown as a sheet of frames taken evenly through the video, left to right, top to bottom, each stamped with its time."
		return v, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return AgentView{}, notFound(name)
	}
	v.Image, v.MIME = b, info.MIME
	v.Note = fmt.Sprintf("image %s (%s, %s", name, info.MIME, size(info.Size))
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		v.Note += ")."
		return v, nil
	}
	v.Note += fmt.Sprintf(", %d×%d", cfg.Width, cfg.Height)
	if (cfg.Width <= agentMaxEdge && cfg.Height <= agentMaxEdge && len(b) <= agentMaxBytes) || info.MIME == "image/gif" && len(b) <= agentMaxBytes {
		v.Note += ")."
		return v, nil
	}
	src, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		v.Note += ")."
		return v, nil
	}
	out, mime, w, h, err := shrink(src, info.MIME == "image/png")
	if err != nil {
		v.Note += ")."
		return v, nil
	}
	v.Image, v.MIME = out, mime
	v.Note += fmt.Sprintf("; shown scaled to %d×%d).", w, h)
	return v, nil
}

// shrink fits img within agentMaxEdge and encodes it: PNG when it came from a PNG and stays small
// enough (keeps screenshot text crisp), otherwise JPEG.
func shrink(img image.Image, preferPNG bool) ([]byte, string, int, int, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w > agentMaxEdge || h > agentMaxEdge {
		if w >= h {
			w, h = agentMaxEdge, max(1, h*agentMaxEdge/b.Dx())
		} else {
			w, h = max(1, w*agentMaxEdge/b.Dy()), agentMaxEdge
		}
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
		img = dst
	}
	var buf bytes.Buffer
	if preferPNG {
		if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&buf, img); err == nil && buf.Len() <= agentMaxBytes {
			return buf.Bytes(), "image/png", w, h, nil
		}
		buf.Reset()
	}
	// JPEG has no alpha: flatten onto white so transparent areas don't turn black.
	flat := image.NewRGBA(img.Bounds())
	draw.Draw(flat, flat.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), img, img.Bounds().Min, draw.Over)
	if err := jpeg.Encode(&buf, flat, &jpeg.Options{Quality: 85}); err != nil {
		return nil, "", 0, 0, err
	}
	return buf.Bytes(), "image/jpeg", w, h, nil
}

func size(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d B", n)
}
