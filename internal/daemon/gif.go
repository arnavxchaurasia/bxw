package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/color/palette"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"bxw/internal/exit"
)

// GIF screen recording with a timed caption / annotation track.
//
// bxw records the browser natively over CDP (Page.startScreencast streams JPEG
// frames, buffered in the daemon for the life of the recording) and, on stop,
// encodes an animated GIF with the Go standard library plus golang.org/x/image
// for text rendering. The recorder also carries an "overlay track": timed
// captions, free text, highlight boxes and arrows that the driving agent adds as
// it performs actions, so a silent demo can be narrated entirely with on-screen
// text — no voice-over. bxw renders the overlays; the AI agent authors them.

const (
	gifDefaultFPS      = 5
	gifDefaultMaxWidth = 800
	gifDefaultQuality  = 60
	gifMaxFPS          = 30
	gifMaxSeconds      = 120
	gifMaxFrames       = 900 // hard memory cap regardless of fps*seconds

	gifDefaultCaptionMs = 2500 // default on-screen duration for a caption/annotation
	gifTextScale        = 2    // integer upscale of the 7x13 bitmap font
)

type gifFrame struct {
	jpeg []byte
	t    time.Time
}

// overlay is one timed annotation, positioned in normalized frame coordinates
// (0..1) so it maps correctly regardless of the screencast's scaled resolution.
// kind is "caption" (bottom subtitle bar, position ignored), "text", "box" or
// "arrow". For box: (fx,fy,fw,fh) is the rectangle. For arrow: (fx,fy) is the
// tail and (fw,fh) the head. For text: (fx,fy) is the top-left.
type overlay struct {
	start, end     time.Duration
	kind           string
	text           string
	fx, fy, fw, fh float64
	col            color.RGBA
}

func (o overlay) activeAt(t time.Duration) bool { return t >= o.start && t <= o.end }

// gifRecorder holds a single in-progress recording on one tab. It lives on the
// tabSession so start, caption/annotate and stop can arrive as separate ops.
type gifRecorder struct {
	mu       sync.Mutex
	frames   []gifFrame
	overlays []overlay
	cancel   context.CancelFunc
	minGap   time.Duration // 1/fps — minimum spacing between kept frames
	maxN     int
	lastKept time.Time
	started  time.Time
	stopped  bool
}

func (r *gifRecorder) isStopped() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopped
}

// addOverlay records one overlay. atMs < 0 means "now" (elapsed since start).
func (r *gifRecorder) addOverlay(o overlay, atMs, forMs int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if atMs < 0 {
		o.start = time.Since(r.started)
	} else {
		o.start = time.Duration(atMs) * time.Millisecond
	}
	dur := forMs
	if dur <= 0 {
		dur = gifDefaultCaptionMs
	}
	o.end = o.start + time.Duration(dur)*time.Millisecond
	r.overlays = append(r.overlays, o)
}

// startGIF begins a screencast recording on the tab.
func (d *Daemon) startGIF(tabID string, fps, maxWidth, quality, maxSeconds int) error {
	sess, err := d.tabSession(tabID)
	if err != nil {
		return err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()

	if sess.gifRec != nil && !sess.gifRec.isStopped() {
		return exit.New(exit.User, "a GIF recording is already in progress on %s (run 'bxw gif %s stop --out <file>' first)", tabID, tabID)
	}

	if fps <= 0 {
		fps = gifDefaultFPS
	}
	if fps > gifMaxFPS {
		fps = gifMaxFPS
	}
	if maxWidth <= 0 {
		maxWidth = gifDefaultMaxWidth
	}
	if quality <= 0 || quality > 100 {
		quality = gifDefaultQuality
	}
	if maxSeconds <= 0 || maxSeconds > gifMaxSeconds {
		maxSeconds = gifMaxSeconds
	}
	maxN := fps * maxSeconds
	if maxN > gifMaxFrames {
		maxN = gifMaxFrames
	}

	recCtx, cancel := context.WithCancel(context.Background())
	rec := &gifRecorder{
		cancel:  cancel,
		minGap:  time.Second / time.Duration(fps),
		maxN:    maxN,
		started: time.Now(),
	}

	q := int64(quality)
	if _, err := cdp.Call(recCtx, sess.conn, page.StartScreencast, page.StartScreencastParams{
		Format:            page.StartScreencastFormatJpeg,
		Quality:           &q,
		MaxWidth:          int64(maxWidth),
		MaxFramesInFlight: 2,
	}); err != nil {
		cancel()
		return exit.New(exit.Upstream, "start screencast on %s: %v", tabID, err)
	}
	sess.gifRec = rec

	// Safety auto-stop so a forgotten recording cannot grow unbounded.
	go func() {
		t := time.NewTimer(time.Duration(maxSeconds) * time.Second)
		defer t.Stop()
		select {
		case <-recCtx.Done():
		case <-t.C:
			rec.mu.Lock()
			rec.stopped = true
			rec.mu.Unlock()
			cancel()
		}
	}()

	// Frame collector: ack every frame (to keep the stream flowing) but keep only
	// one per minGap, up to maxN.
	go func() {
		for ev, evErr := range cdp.Events(recCtx, sess.conn, page.ScreencastFrame) {
			if evErr != nil {
				return
			}
			_, _ = cdp.Call(recCtx, sess.conn, page.ScreencastFrameAck, page.ScreencastFrameAckParams{SessionID: ev.SessionID})
			now := time.Now()
			rec.mu.Lock()
			if rec.stopped {
				rec.mu.Unlock()
				return
			}
			if (rec.lastKept.IsZero() || now.Sub(rec.lastKept) >= rec.minGap) && len(rec.frames) < rec.maxN {
				cp := make([]byte, len(ev.Data))
				copy(cp, ev.Data)
				rec.frames = append(rec.frames, gifFrame{jpeg: cp, t: now})
				rec.lastKept = now
			}
			if len(rec.frames) >= rec.maxN {
				rec.stopped = true
				rec.mu.Unlock()
				cancel()
				return
			}
			rec.mu.Unlock()
		}
	}()

	return nil
}

// addCaption queues a bottom-of-frame subtitle on the active recording.
func (d *Daemon) addCaption(tabID, text string, atMs, forMs int, col color.RGBA) error {
	rec, err := d.activeRec(tabID)
	if err != nil {
		return err
	}
	rec.addOverlay(overlay{kind: "caption", text: text, col: col}, atMs, forMs)
	return nil
}

// addAnnotation queues a box / arrow / text annotation on the active recording.
// When target (a ref like "e12" or a CSS/text selector) is non-empty, bxw senses
// the element's own rectangle and positions the annotation around it — the caller
// does not supply coordinates. Otherwise fx,fy,fw,fh (0..1 fractions) are used.
func (d *Daemon) addAnnotation(tabID, kind, text, target string, fx, fy, fw, fh float64, atMs, forMs int, col color.RGBA) error {
	switch kind {
	case "box", "arrow", "text":
	default:
		return exit.New(exit.User, "annotation kind must be box, arrow, or text (got %q)", kind)
	}
	sess, err := d.tabSession(tabID)
	if err != nil {
		return err
	}
	if sess.gifRec == nil || sess.gifRec.isStopped() {
		return exit.New(exit.User, "no GIF recording in progress on %s (run 'bxw gif %s start' first)", tabID, tabID)
	}

	if strings.TrimSpace(target) != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		ex, ey, ew, eh, rerr := elementNormRect(ctx, sess, target)
		cancel()
		if rerr != nil {
			return rerr
		}
		switch kind {
		case "box":
			const pad = 0.012
			fx, fy = ex-pad, ey-pad
			fw, fh = ew+2*pad, eh+2*pad
		case "arrow":
			// Head points at the element's center; tail sits down-left of it.
			hx, hy := ex+ew/2, ey+eh/2
			tx, ty := hx-0.16, hy+0.16
			if tx < 0.01 {
				tx = 0.01
			}
			if ty > 0.80 {
				ty = 0.80
			}
			fx, fy = tx, ty
			fw, fh = hx, hy
		case "text":
			fx, fy = ex, ey-0.06
			if fy < 0 {
				fy = ey + eh + 0.01
			}
		}
	}

	sess.gifRec.addOverlay(overlay{kind: kind, text: text, fx: fx, fy: fy, fw: fw, fh: fh, col: col}, atMs, forMs)
	return nil
}

// elementNormRect resolves a ref/selector to its bounding rect expressed as 0..1
// fractions of the viewport — scale-independent, so it maps onto the (downscaled)
// screencast frame directly.
func elementNormRect(ctx context.Context, sess *tabSession, target string) (fx, fy, fw, fh float64, err error) {
	sel, serr := sess.selector(ctx, target)
	if serr != nil {
		return 0, 0, 0, 0, serr
	}
	q, _ := json.Marshal(sel)
	expr := fmt.Sprintf(`(() => {
		const el = %s;
		if (!el) return null;
		const r = el.getBoundingClientRect();
		const W = window.innerWidth || 1, H = window.innerHeight || 1;
		return {x: r.left / W, y: r.top / H, w: r.width / W, h: r.height / H};
	})()`, resolveElExpr(q))
	var out *struct {
		X, Y, W, H float64
	}
	if err = sess.eval(ctx, expr, &out); err != nil {
		return 0, 0, 0, 0, err
	}
	if out == nil {
		return 0, 0, 0, 0, exit.New(exit.User, "annotation target %q not found on the page", target)
	}
	return out.X, out.Y, out.W, out.H, nil
}

func (d *Daemon) activeRec(tabID string) (*gifRecorder, error) {
	sess, err := d.tabSession(tabID)
	if err != nil {
		return nil, err
	}
	if sess.gifRec == nil || sess.gifRec.isStopped() {
		return nil, exit.New(exit.User, "no GIF recording in progress on %s (run 'bxw gif %s start' first)", tabID, tabID)
	}
	return sess.gifRec, nil
}

// gifStatus reports the state of a tab's recording.
func (d *Daemon) gifStatus(tabID string) (recording bool, frames, overlays int, elapsed time.Duration) {
	sess, err := d.tabSession(tabID)
	if err != nil || sess.gifRec == nil {
		return false, 0, 0, 0
	}
	rec := sess.gifRec
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return !rec.stopped, len(rec.frames), len(rec.overlays), time.Since(rec.started)
}

// stopGIF ends the recording, stops the screencast, and encodes the buffered
// frames (with their overlay track burned in) into an animated GIF.
func (d *Daemon) stopGIF(tabID string) ([]byte, int, error) {
	sess, err := d.tabSession(tabID)
	if err != nil {
		return nil, 0, err
	}
	sess.mu.Lock()
	rec := sess.gifRec
	sess.gifRec = nil
	sess.mu.Unlock()
	if rec == nil {
		return nil, 0, exit.New(exit.User, "no GIF recording in progress on %s (run 'bxw gif %s start' first)", tabID, tabID)
	}

	rec.mu.Lock()
	rec.stopped = true
	frames := rec.frames
	overlays := rec.overlays
	rec.mu.Unlock()
	rec.cancel()

	_, _ = cdp.Call(context.Background(), sess.conn, page.StopScreencast, cdp.Empty{})

	data, err := encodeGIF(frames, overlays)
	if err != nil {
		return nil, len(frames), err
	}
	return data, len(frames), nil
}

// encodeGIF turns captured JPEG frames (plus their overlay track) into an
// animated GIF using the standard library for codec work and x/image for text.
func encodeGIF(frames []gifFrame, overlays []overlay) ([]byte, error) {
	if len(frames) == 0 {
		return nil, exit.New(exit.User, "no frames were captured (the page may not have rendered any updates)")
	}
	base := frames[0].t
	g := &gif.GIF{}
	for i, f := range frames {
		src, derr := jpeg.Decode(bytes.NewReader(f.jpeg))
		if derr != nil {
			continue
		}
		b := src.Bounds()
		// Draw onto an RGBA canvas so overlays can be composited before quantizing.
		rgba := image.NewRGBA(b)
		draw.Draw(rgba, b, src, b.Min, draw.Src)

		if len(overlays) > 0 {
			drawOverlays(rgba, overlays, f.t.Sub(base))
		}

		pal := image.NewPaletted(b, palette.Plan9)
		draw.FloydSteinberg.Draw(pal, b, rgba, b.Min)
		g.Image = append(g.Image, pal)
		g.Disposal = append(g.Disposal, gif.DisposalNone)

		delay := 10
		if i+1 < len(frames) {
			delay = int(frames[i+1].t.Sub(f.t).Milliseconds() / 10)
		}
		if delay < 2 {
			delay = 2
		}
		if delay > 500 {
			delay = 500
		}
		g.Delay = append(g.Delay, delay)
	}
	if len(g.Image) == 0 {
		return nil, exit.New(exit.Upstream, "all %d captured frames failed to decode", len(frames))
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, g); err != nil {
		return nil, exit.New(exit.Internal, "encode gif: %v", err)
	}
	return buf.Bytes(), nil
}

// drawOverlays renders every overlay active at frame time t onto the RGBA frame.
// Annotations are drawn first, captions last (always on top).
func drawOverlays(dst *image.RGBA, overlays []overlay, t time.Duration) {
	b := dst.Bounds()
	W, H := b.Dx(), b.Dy()
	for _, o := range overlays {
		if !o.activeAt(t) || o.kind == "caption" {
			continue
		}
		switch o.kind {
		case "box":
			x0, y0 := b.Min.X+int(o.fx*float64(W)), b.Min.Y+int(o.fy*float64(H))
			x1, y1 := x0+int(o.fw*float64(W)), y0+int(o.fh*float64(H))
			drawRectOutline(dst, image.Rect(x0, y0, x1, y1), o.col, 3)
			if o.text != "" {
				drawLabel(dst, o.text, x0, y0-(13*gifTextScale+6), o.col)
			}
		case "arrow":
			x0, y0 := b.Min.X+int(o.fx*float64(W)), b.Min.Y+int(o.fy*float64(H))
			x1, y1 := b.Min.X+int(o.fw*float64(W)), b.Min.Y+int(o.fh*float64(H))
			drawArrow(dst, x0, y0, x1, y1, o.col)
			if o.text != "" {
				drawLabel(dst, o.text, x0, y0-(13*gifTextScale+6), o.col)
			}
		case "text":
			x0, y0 := b.Min.X+int(o.fx*float64(W)), b.Min.Y+int(o.fy*float64(H))
			drawLabel(dst, o.text, x0, y0, o.col)
		}
	}
	for _, o := range overlays {
		if o.kind == "caption" && o.activeAt(t) {
			drawCaption(dst, o.text)
		}
	}
}

// --- text + shape primitives (basicfont 7x13, integer-upscaled) ---

func textFace() font.Face { return basicfont.Face7x13 }

// renderText draws s onto a tightly-sized transparent RGBA at 1x.
func renderText(s string, col color.Color) *image.RGBA {
	face := textFace()
	d := &font.Drawer{Src: image.NewUniform(col), Face: face}
	w := d.MeasureString(s).Ceil()
	if w < 1 {
		w = 1
	}
	asc := face.Metrics().Ascent.Ceil()
	h := face.Metrics().Height.Ceil() + 2
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	d.Dst = img
	d.Dot = fixed.P(0, asc)
	d.DrawString(s)
	return img
}

// drawScaled nearest-neighbour upscales src onto dst at (x,y) by scale.
func drawScaled(dst draw.Image, src image.Image, x, y, scale int) {
	sb := src.Bounds()
	dr := image.Rect(x, y, x+sb.Dx()*scale, y+sb.Dy()*scale)
	xdraw.NearestNeighbor.Scale(dst, dr, src, sb, xdraw.Over, nil)
}

func fillRect(dst draw.Image, r image.Rectangle, col color.Color) {
	draw.Draw(dst, r, image.NewUniform(col), image.Point{}, draw.Over)
}

func drawRectOutline(dst draw.Image, r image.Rectangle, col color.Color, th int) {
	r = r.Canon()
	fillRect(dst, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+th), col)
	fillRect(dst, image.Rect(r.Min.X, r.Max.Y-th, r.Max.X, r.Max.Y), col)
	fillRect(dst, image.Rect(r.Min.X, r.Min.Y, r.Min.X+th, r.Max.Y), col)
	fillRect(dst, image.Rect(r.Max.X-th, r.Min.Y, r.Max.X, r.Max.Y), col)
}

// drawLabel draws text with a solid background chip at (x,y).
func drawLabel(dst *image.RGBA, text string, x, y int, bg color.RGBA) {
	ti := renderText(text, color.White)
	tw, th := ti.Bounds().Dx()*gifTextScale, ti.Bounds().Dy()*gifTextScale
	pad := 3
	if y < dst.Bounds().Min.Y {
		y = dst.Bounds().Min.Y
	}
	if x < dst.Bounds().Min.X {
		x = dst.Bounds().Min.X
	}
	chip := color.RGBA{bg.R, bg.G, bg.B, 220}
	fillRect(dst, image.Rect(x-pad, y-pad, x+tw+pad, y+th+pad), chip)
	drawScaled(dst, ti, x, y, gifTextScale)
}

// drawCaption draws a centered, word-wrapped subtitle bar across the bottom.
func drawCaption(dst *image.RGBA, text string) {
	b := dst.Bounds()
	charW := 7 * gifTextScale
	margin := 16
	maxChars := (b.Dx() - 2*margin) / charW
	if maxChars < 8 {
		maxChars = 8
	}
	lines := wrapText(text, maxChars)
	lineH := (13 + 2) * gifTextScale
	padY := 8
	barH := lineH*len(lines) + 2*padY
	bar := image.Rect(b.Min.X, b.Max.Y-barH, b.Max.X, b.Max.Y)
	fillRect(dst, bar, color.RGBA{0, 0, 0, 170})
	for i, ln := range lines {
		ti := renderText(ln, color.White)
		tw := ti.Bounds().Dx() * gifTextScale
		x := b.Min.X + (b.Dx()-tw)/2
		y := b.Max.Y - barH + padY + i*lineH
		drawScaled(dst, ti, x, y, gifTextScale)
	}
}

func wrapText(s string, maxChars int) []string {
	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{""}
	}
	var lines []string
	cur := ""
	for _, w := range words {
		switch {
		case cur == "":
			cur = w
		case len(cur)+1+len(w) <= maxChars:
			cur += " " + w
		default:
			lines = append(lines, cur)
			cur = w
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// drawArrow draws a line from (x0,y0) to (x1,y1) with a blob arrowhead at the head.
func drawArrow(dst *image.RGBA, x0, y0, x1, y1 int, col color.Color) {
	drawThickLine(dst, x0, y0, x1, y1, col, 3)
	for dx := -4; dx <= 4; dx++ {
		for dy := -4; dy <= 4; dy++ {
			if dx*dx+dy*dy <= 16 {
				dst.Set(x1+dx, y1+dy, col)
			}
		}
	}
}

func drawThickLine(dst *image.RGBA, x0, y0, x1, y1 int, col color.Color, th int) {
	dx := abs(x1 - x0)
	dy := -abs(y1 - y0)
	sx := sign(x1 - x0)
	sy := sign(y1 - y0)
	err := dx + dy
	for {
		for bx := 0; bx < th; bx++ {
			for by := 0; by < th; by++ {
				dst.Set(x0+bx, y0+by, col)
			}
		}
		if x0 == x1 && y0 == y1 {
			break
		}
		e2 := 2 * err
		if e2 >= dy {
			err += dy
			x0 += sx
		}
		if e2 <= dx {
			err += dx
			y0 += sy
		}
	}
}

func abs(a int) int {
	if a < 0 {
		return -a
	}
	return a
}

func sign(a int) int {
	switch {
	case a > 0:
		return 1
	case a < 0:
		return -1
	default:
		return 0
	}
}

// parseOverlayColor maps a name or #rrggbb to an RGBA, defaulting to def.
func parseOverlayColor(s string, def color.RGBA) color.RGBA {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return def
	case "red":
		return color.RGBA{220, 38, 38, 255}
	case "green":
		return color.RGBA{22, 163, 74, 255}
	case "blue":
		return color.RGBA{37, 99, 235, 255}
	case "yellow":
		return color.RGBA{234, 179, 8, 255}
	case "orange":
		return color.RGBA{234, 88, 12, 255}
	case "black":
		return color.RGBA{0, 0, 0, 255}
	case "white":
		return color.RGBA{255, 255, 255, 255}
	}
	if strings.HasPrefix(s, "#") && len(s) == 7 {
		r, e1 := parseHexByte(s[1:3])
		gg, e2 := parseHexByte(s[3:5])
		bb, e3 := parseHexByte(s[5:7])
		if e1 == nil && e2 == nil && e3 == nil {
			return color.RGBA{uint8(r), uint8(gg), uint8(bb), 255}
		}
	}
	return def
}

func parseHexByte(s string) (int, error) {
	v := 0
	for _, c := range s {
		v <<= 4
		switch {
		case c >= '0' && c <= '9':
			v |= int(c - '0')
		case c >= 'a' && c <= 'f':
			v |= int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v |= int(c-'A') + 10
		default:
			return 0, exit.New(exit.User, "bad hex byte %q", s)
		}
	}
	return v, nil
}
