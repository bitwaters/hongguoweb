package media

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type job struct {
	plan     *Plan
	key      string
	asset    *asset
	status   int
	complete bool
}

func (g *Gateway) Prepare(id string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweep()
	p := g.plans[id]
	if p == nil {
		return 410
	}
	if p.level == 1 {
		return 409
	}
	if p.job == nil {
		key := p.v.key(p.level)
		j := g.jobs[key]
		if j == nil {
			j = &job{plan: p, key: key, status: 202}
			if hit := g.disk.hit(key); hit != nil {
				j.asset = hit
				j.complete = true
				j.status = 200
			} else {
				if len(g.waiting) >= g.cfg.Waiting && (g.running >= g.cfg.Jobs || p.level == 3 && g.transcoding >= g.cfg.Transcodes) {
					return 429
				}
				g.jobs[key] = j
				g.waiting = append(g.waiting, j)
			}
		}
		p.job = j
		g.dispatch()
	}
	p.last = time.Now()
	if p.job.status == 200 && !g.disk.valid(p.job.asset) {
		return 410
	}
	return p.job.status
}
func (g *Gateway) dispatch() {
	for i := 0; i < len(g.waiting) && g.running < g.cfg.Jobs; {
		j := g.waiting[i]
		if j.plan.level == 3 {
			if g.transcoding == g.cfg.Transcodes {
				i++
				continue
			}
			g.transcoding++
		}
		g.waiting = append(g.waiting[:i], g.waiting[i+1:]...)
		g.running++
		g.wg.Add(1)
		go g.execute(j)
	}
}
func (g *Gateway) execute(j *job) {
	defer g.wg.Done()
	status := g.process(j)
	g.mu.Lock()
	defer g.mu.Unlock()
	if j.status == 200 && status != 200 {
		status = 410
	}
	j.complete = true
	j.status = status
	for _, p := range g.plans {
		if p.job == j {
			p.last = time.Now()
		}
	}
	delete(g.jobs, j.key)
	g.running--
	if j.plan.level == 3 {
		g.transcoding--
	}
	g.dispatch()
}
func (g *Gateway) process(j *job) int {
	p := j.plan
	limit := int64(g.cfg.InputMB) << 20
	if p.v.Size > limit {
		return 422
	}
	var keyArgs []string
	if p.v.Protected {
		if g.profileDir == "" {
			return 422
		}
		raw, e := os.ReadFile(filepath.Join(g.profileDir, p.v.ID+".hex"))
		if e != nil || len(raw) != 32 {
			return 422
		}
		if _, e = hex.DecodeString(string(raw)); e != nil {
			return 422
		}
		keyArgs = []string{"-decryption_key", string(raw)}
	}
	maxOut := limit + (4 << 20)
	if p.level == 3 {
		maxOut = limit * 3
	}
	a, fresh := g.disk.allocate(j.key, limit, maxOut)
	if a == nil {
		return 503
	}
	g.mu.Lock()
	j.asset = a
	g.mu.Unlock()
	if !fresh {
		return 200
	}
	success := false
	defer func() { g.disk.finish(a, success) }()
	file := filepath.Join(a.path, "input")
	if code := g.download(p, file, limit); code != 0 {
		return code
	}
	status := g.convert(j, a.path, keyArgs, maxOut)
	if err := os.Remove(file); err != nil {
		return 503
	}
	success = status == 200
	return status
}
func (g *Gateway) download(p *Plan, path string, limit int64) int {
	ctx, cancel := context.WithTimeout(g.ctx, 90*time.Second)
	defer cancel()
	raw := p.url
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 || p.expires > 0 && time.Now().Unix() >= p.expires {
			var status int
			raw, _, status = g.updated(ctx, p.v)
			if status != 0 {
				return 503
			}
		}
		req, e := http.NewRequestWithContext(ctx, "GET", raw, nil)
		if e != nil {
			return 422
		}
		res, e := g.client.Do(req)
		if e != nil {
			return 503
		}
		if res.StatusCode == 403 || res.StatusCode == 401 {
			res.Body.Close()
			continue
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return 503
		}
		if res.ContentLength > limit {
			return 422
		}
		f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return 503
		}
		n, e := io.Copy(f, io.LimitReader(res.Body, limit+1))
		closeErr := f.Close()
		if e != nil || closeErr != nil {
			return 503
		}
		if n > limit || n == 0 {
			return 422
		}
		return 0
	}
	return 503
}

func (g *Gateway) convert(j *job, dir string, keyArgs []string, limit int64) int {
	ctx, cancel := context.WithTimeout(g.ctx, 5*time.Minute)
	defer cancel()
	input := append([]string{"-protocol_whitelist", "file", "-f", "mov"}, keyArgs...)
	probe := exec.CommandContext(ctx, "ffprobe", append(input, "-v", "error", "-of", "json", "-show_entries", "stream=codec_type,codec_name,profile,channels:format=duration", "input")...)
	probe.Dir = dir
	data, e := probe.Output()
	if ctx.Err() != nil {
		return 503
	}
	var info struct {
		Streams []struct {
			Type     string `json:"codec_type"`
			Name     string `json:"codec_name"`
			Profile  string
			Channels int
		}
		Format struct {
			Duration float64 `json:"duration,string"`
		}
	}
	if e != nil || json.Unmarshal(data, &info) != nil {
		return 422
	}
	audio, video := "none", ""
	copyAudio := false
	for _, st := range info.Streams {
		if st.Type == "audio" && audio == "none" {
			audio = st.Name
			copyAudio = audio == "aac" && st.Profile == "LC" && (st.Channels == 1 || st.Channels == 2)
		}
		if st.Type == "video" && video == "" {
			video = st.Name
		}
	}
	if video == "" {
		return 422
	}
	args := append([]string{"-nostdin", "-v", "error", "-xerror"}, input...)
	args = append(args, "-i", "input", "-map", "0:v:0", "-map", "0:a:0?")
	if j.plan.level == 2 {
		if video != j.plan.v.Video || audio != j.plan.v.Audio {
			return 422
		}
		args = append(args, "-c", "copy", "-movflags", "+faststart", "partial.mp4")
	} else {
		args = append(args, "-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p", "-flags", "+cgop", "-force_key_frames", "expr:gte(t,n_forced*2)")
		if copyAudio {
			args = append(args, "-c:a", "copy")
		} else if audio != "none" {
			args = append(args, "-c:a", "aac", "-profile:a", "aac_low", "-ac", "2", "-ar", "48000")
		}
		args = append(args, "-hls_time", "2", "-hls_playlist_type", "event", "-hls_flags", "independent_segments+temp_file", "-hls_segment_filename", "seg_%05d.ts", "index.m3u8")
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.Dir = dir
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return 503
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	st, e := os.Stat(filepath.Join(dir, "input"))
	if e != nil {
		cancel()
		<-done
		return 503
	}
	ready := false
	for {
		select {
		case err := <-done:
			elapsed := time.Since(start)
			slog.Info("ffmpeg", "level", j.plan.level, "elapsed_ms", elapsed.Milliseconds(), "speed", info.Format.Duration/elapsed.Seconds(), "success", err == nil)
			if ctx.Err() != nil || usage(dir)-st.Size() > limit {
				return 503
			}
			if err != nil {
				if j.plan.v.Protected {
					return 422
				}
				return 503
			}
			if j.plan.level == 2 {
				// Stream copy alone can succeed with an incorrect test key.
				// Verify a decoded sample before the file becomes readable.
				if j.plan.v.Protected {
					check := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-xerror", "-protocol_whitelist", "file", "-f", "mov", "-i", "partial.mp4", "-t", "1", "-f", "null", "-")
					check.Dir = dir
					if check.Run() != nil {
						if ctx.Err() != nil {
							return 503
						}
						return 422
					}
				}
				if os.Rename(filepath.Join(dir, "partial.mp4"), filepath.Join(dir, "out.mp4")) != nil {
					return 503
				}
			} else if !published(dir, true) {
				return 503
			}
			return 200
		case <-ticker.C:
			if usage(dir)-st.Size() > limit {
				cancel()
				<-done
				return 503
			}
			if !ready && j.plan.level == 3 && published(dir, false) {
				g.mu.Lock()
				j.status = 200
				g.mu.Unlock()
				ready = true
			}
		}
	}
}
func published(dir string, complete bool) bool {
	b, e := os.ReadFile(filepath.Join(dir, "index.m3u8"))
	if e != nil || !strings.Contains(string(b), "seg_00000.ts") || complete && !strings.Contains(string(b), "#EXT-X-ENDLIST") {
		return false
	}
	st, e := os.Stat(filepath.Join(dir, "seg_00000.ts"))
	return e == nil && st.Size() > 0
}
