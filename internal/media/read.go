package media

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var segment = regexp.MustCompile(`^seg_[0-9]{5,}\.ts$`)

// Read returns a status only if no response has been committed.
func (g *Gateway) Read(w http.ResponseWriter, r *http.Request, id, name string) int {
	g.mu.Lock()
	g.sweep()
	p := g.plans[id]
	if p == nil {
		g.mu.Unlock()
		return 410
	}
	if (p.level == 3) != (name != "") {
		g.mu.Unlock()
		return 404
	}
	if p.level == 1 {
		select {
		case g.direct <- struct{}{}:
			defer func() { <-g.direct }()
		default:
			g.mu.Unlock()
			return 429
		}
		p.refs++
		g.mu.Unlock()
		defer func() { g.mu.Lock(); p.refs--; p.last = time.Now(); g.mu.Unlock() }()
		return g.stream(w, r, p)
	}
	if p.job == nil || p.job.status != 200 {
		code := 409
		if p.job != nil && p.job.status == 410 {
			code = 410
		}
		g.mu.Unlock()
		return code
	}
	a := p.job.asset
	if !g.disk.pin(a) {
		g.mu.Unlock()
		return 410
	}
	p.refs++
	g.mu.Unlock()
	defer func() { g.disk.release(a); g.mu.Lock(); p.refs--; p.last = time.Now(); g.mu.Unlock() }()
	switch {
	case name == "":
		name = "out.mp4"
		w.Header().Set("Content-Type", "video/mp4")
	case name == "index.m3u8":
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
	case segment.MatchString(name):
		w.Header().Set("Content-Type", "video/mp2t")
	default:
		return 404
	}
	f, e := os.Open(filepath.Join(a.path, name))
	if e != nil {
		return 410
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return 410
	}
	if name != "index.m3u8" {
		w.Header().Set("ETag", fmt.Sprintf(`"%s-%s"`, filepath.Base(a.path), name))
	}
	http.ServeContent(w, r, name, st.ModTime(), f)
	return 0
}
func strong(tag string) bool {
	return len(tag) > 2 && strings.HasPrefix(tag, `"`) && strings.HasSuffix(tag, `"`)
}
func (g *Gateway) stream(w http.ResponseWriter, r *http.Request, p *Plan) int {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	idle := g.cfg.StreamIdle
	p.directMu.Lock()
	if p.changed {
		p.directMu.Unlock()
		return 409
	}
	raw, expiry := p.url, p.expires
	p.directMu.Unlock()
	var res *http.Response
	for attempt := 0; attempt < 2; attempt++ {
		refreshed := attempt > 0 || expiry > 0 && time.Now().Unix() >= expiry
		if refreshed {
			var code int
			raw, expiry, code = g.updated(ctx, p.v)
			if code != 0 {
				return code
			}
		}
		req, e := http.NewRequestWithContext(ctx, r.Method, raw, nil)
		if e != nil {
			return 502
		}
		for _, k := range []string{"Range", "If-Range"} {
			if v := r.Header.Get(k); v != "" {
				req.Header.Set(k, v)
			}
		}
		req.Header.Set("Accept-Encoding", "identity")
		timer := time.AfterFunc(idle, cancel)
		res, e = g.client.Do(req)
		timer.Stop()
		if e != nil {
			if ctx.Err() != nil {
				return 504
			}
			return 502
		}
		if attempt == 0 && (res.StatusCode == 401 || res.StatusCode == 403) {
			res.Body.Close()
			continue
		}
		defer res.Body.Close()
		if res.StatusCode != 200 && res.StatusCode != 206 && res.StatusCode != 416 {
			return 502
		}
		tag := res.Header.Get("ETag")
		p.directMu.Lock()
		if refreshed && (!strong(tag) || tag != p.etag) || strong(p.etag) && strong(tag) && p.etag != tag {
			p.changed = true
		}
		if p.changed {
			p.directMu.Unlock()
			return 409
		}
		if strong(tag) {
			p.etag = tag
		}
		if refreshed {
			p.url, p.expires = raw, expiry
		}
		p.directMu.Unlock()
		break
	}
	for _, k := range []string{"Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := res.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	typ := "video/mp4"
	if strings.HasPrefix(res.Header.Get("Content-Type"), "multipart/byteranges;") {
		typ = res.Header.Get("Content-Type")
	}
	w.Header().Set("Content-Type", typ)
	w.WriteHeader(res.StatusCode)
	if r.Method == "HEAD" {
		return 0
	}
	ctrl := http.NewResponseController(w)
	defer ctrl.SetWriteDeadline(time.Time{})
	buf := make([]byte, 32768)
	for {
		timer := time.AfterFunc(idle, cancel)
		n, e := res.Body.Read(buf)
		timer.Stop()
		if n > 0 {
			ctrl.SetWriteDeadline(time.Now().Add(idle))
			if _, err := w.Write(buf[:n]); err != nil {
				return 0
			}
		}
		if e != nil {
			if e != io.EOF && r.Context().Err() == nil {
				panic(http.ErrAbortHandler)
			}
			return 0
		}
	}
}

func allowed(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, suffix := range []string{".byteimg.com", ".fqnovelpic.com", ".fqnovelstatic.com", ".pstatp.com"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}
func (g *Gateway) Image(w http.ResponseWriter, r *http.Request, raw string) int {
	u, e := url.Parse(raw)
	if e != nil || !allowed(u) || len(raw) > 8192 {
		return 400
	}
	key := fmt.Sprintf("img:%x", sha256.Sum256([]byte(raw)))
	a := g.disk.hit(key)
	if a == nil {
		res := g.imageFlight.DoChan(key, func() (any, error) {
			if hit := g.disk.hit(key); hit != nil {
				return hit, nil
			}
			select {
			case g.imageSlots <- struct{}{}:
				defer func() { <-g.imageSlots }()
			default:
				return 429, nil
			}
			select {
			case g.images <- struct{}{}:
				defer func() { <-g.images }()
			case <-g.ctx.Done():
				return 503, nil
			}
			return g.fetchImage(key, u), nil
		})
		select {
		case <-r.Context().Done():
			return 0
		case result := <-res:
			if code, ok := result.Val.(int); ok {
				return code
			}
			a = result.Val.(*asset)
		}
	}
	if !g.disk.pin(a) {
		return 503
	}
	defer g.disk.release(a)
	f, err := os.Open(filepath.Join(a.path, "cover"))
	if err != nil {
		return 502
	}
	defer f.Close()
	w.Header().Set("Cache-Control", "public, max-age=604800, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "cover", time.Time{}, f)
	return 0
}
func (g *Gateway) fetchImage(key string, u *url.URL) any {
	const maxImage = 2 << 20
	a, fresh := g.disk.allocate(key, 0, maxImage)
	if a == nil {
		return 503
	}
	if !fresh {
		return a
	}
	ok := false
	defer func() { g.disk.finish(a, ok) }()
	client := *g.client
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 4 || !allowed(req.URL) {
			return errors.New("invalid image redirect")
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(g.ctx, 12*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return 400
	}
	resp, e := client.Do(req)
	if e != nil {
		return 502
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength > maxImage || !strings.HasPrefix(resp.Header.Get("Content-Type"), "image/") {
		return 502
	}
	body, e := io.ReadAll(io.LimitReader(resp.Body, maxImage+1))
	if e != nil || len(body) > maxImage {
		return 502
	}
	// The official catalog serves HEIC thumbnails. Decode only the first
	// image from a bounded local file and publish a browser-compatible JPEG.
	if len(body) >= 16 && string(body[4:12]) == "ftypheic" {
		if os.WriteFile(filepath.Join(a.path, "source.heic"), body, 0600) != nil {
			return 503
		}
		cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-protocol_whitelist", "file", "-max_pixels", "16777216", "-threads", "1", "-f", "mov", "-i", "source.heic", "-frames:v", "1", "-filter_threads", "1", "-vf", "scale=w=720:h=1080:force_original_aspect_ratio=decrease", "-c:v", "mjpeg", "-threads", "1", "-q:v", "3", "-f", "image2pipe", "pipe:1")
		cmd.Dir = a.path
		body, e = cmd.Output()
		if os.Remove(filepath.Join(a.path, "source.heic")) != nil {
			return 503
		}
		if e != nil || len(body) > maxImage || http.DetectContentType(body) != "image/jpeg" {
			return 502
		}
	}
	if !strings.HasPrefix(http.DetectContentType(body), "image/") {
		return 502
	}
	temp := filepath.Join(a.path, "partial")
	if os.WriteFile(temp, body, 0600) != nil || os.Rename(temp, filepath.Join(a.path, "cover")) != nil {
		return 503
	}
	ok = true
	return a
}
