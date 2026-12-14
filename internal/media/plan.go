// Package media binds browser playback requests to immutable upstream variants.
package media

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/beilunyang/openhongguo/sdk/model"
	"golang.org/x/sync/singleflight"
	"hgweb/internal/config"
	"hgweb/internal/hongguo"
	"hgweb/internal/store"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Source interface {
	Playback(context.Context, string, bool) (*model.Playback, error)
}
type Request struct {
	SupportHEVC      bool
	ForceTranscode   bool
	PreferredQuality string
	Capabilities     struct {
		MP4Types         []string
		NativeHLS, HlsJS bool
	}
}
type Result struct {
	Mode      string   `json:"mode"`
	URL       string   `json:"playUrl"`
	Prepare   *string  `json:"prepareUrl"`
	Quality   string   `json:"quality"`
	Qualities []string `json:"qualities"`
	Video     string   `json:"videoCodec"`
	Audio     *string  `json:"audioCodec"`
	Duration  int      `json:"duration"`
}
type profile struct {
	Audio     string
	Container string
}
type variant struct {
	ID, VideoID, Quality, Video, Audio, Container string
	Width, Height                                 int
	Bitrate, Size                                 int64
	Protected                                     bool
}

func codec(s string) string {
	switch strings.ToLower(strings.SplitN(strings.TrimSpace(s), ".", 2)[0]) {
	case "hevc", "hvc1", "hev1", "bytevc1", "h265":
		return "hevc"
	case "avc1", "avc3", "h264", "avc":
		return "h264"
	case "vvc", "vvc1", "vvi1", "h266":
		return "vvc"
	case "mp4a", "aac":
		return "aac"
	case "ac-3", "ac3":
		return "ac3"
	}
	return ""
}
func (q Request) compatible(v variant) bool {
	if v.Video == "" || v.Video == "vvc" || v.Video == "hevc" && !q.SupportHEVC || v.Audio == "" {
		return false
	}
	for _, kind := range q.Capabilities.MP4Types {
		typ, params, e := mime.ParseMediaType(kind)
		if e != nil || typ != "video/mp4" {
			continue
		}
		tracks := strings.Split(params["codecs"], ",")
		if codec(tracks[0]) != v.Video {
			continue
		}
		if v.Audio == "none" || len(tracks) == 2 && codec(tracks[1]) == v.Audio {
			return true
		}
	}
	return false
}
func (v variant) key(level int) string {
	data, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(append(data, byte(level))))
}

type Plan struct {
	v        variant
	level    int
	url      string
	expires  int64
	last     time.Time
	refs     int
	job      *job
	directMu sync.Mutex
	etag     string
	changed  bool
}
type Gateway struct {
	cfg                        config.Config
	src                        Source
	client                     *http.Client
	disk                       *disk
	mu                         sync.Mutex
	plans                      map[string]*Plan
	jobs                       map[string]*job
	waiting                    []*job
	running, transcoding       int
	direct, images, imageSlots chan struct{}
	imageFlight                singleflight.Group
	ctx                        context.Context
	cancel                     context.CancelFunc
	wg                         sync.WaitGroup
	profileDir                 string
}

func New(cfg config.Config, src Source, c *http.Client) (*Gateway, error) {
	d, e := openDisk(cfg)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(context.Background())
	g := &Gateway{cfg: cfg, src: src, disk: d, client: c, ctx: ctx, cancel: cancel, profileDir: os.Getenv("MEDIA_PROFILE_DIR"), plans: map[string]*Plan{}, jobs: map[string]*job{}, direct: make(chan struct{}, cfg.Streams), images: make(chan struct{}, cfg.Images), imageSlots: make(chan struct{}, cfg.Images+cfg.ImageQueue)}
	return g, nil
}
func (g *Gateway) Close() { g.cancel(); g.wg.Wait() }
func (g *Gateway) sweep() {
	now := time.Now()
	for id, p := range g.plans {
		if p.refs == 0 && (p.job == nil || p.job.complete) && now.Sub(p.last) >= g.cfg.Idle {
			delete(g.plans, id)
		}
	}
}
func (g *Gateway) Log() {
	g.mu.Lock()
	g.sweep()
	slog.Info("media", "plans", len(g.plans), "running", g.running, "transcoding", g.transcoding, "queued", len(g.waiting), "streams", len(g.direct), "images", len(g.images))
	g.mu.Unlock()
	g.disk.maintain()
}

// The SDK does not declare the audio track or final container. Only trust
// operator-supplied metadata for the exact episode and representation.
func (g *Gateway) variant(pb *model.Playback, st model.Stream) variant {
	q := st.Definition
	if q == "" {
		q = st.Quality
	}
	if q == "" {
		q = fmt.Sprint(st.Height) + "p"
	}
	v := variant{pb.EpisodeID, pb.VideoID, q, codec(st.Codec), "", "", st.Width, st.Height, st.Bitrate, st.Size, st.Protected || pb.Protected || st.Encryption != ""}
	if g.profileDir != "" {
		var pr profile
		data, err := os.ReadFile(filepath.Join(g.profileDir, v.ID+".json"))
		if err == nil && json.Unmarshal(data, &pr) == nil {
			v.Audio, v.Container = pr.Audio, pr.Container
		}
	}
	return v
}
func (g *Gateway) Resolve(ctx context.Context, id string, q Request) (Result, int, error) {
	var out Result
	g.mu.Lock()
	g.sweep()
	full := len(g.plans) >= g.cfg.Plans
	g.mu.Unlock()
	if full {
		return out, 429, nil
	}
	pb, e := g.src.Playback(ctx, id, false)
	if e != nil {
		return out, 0, e
	}
	if pb == nil || pb.EpisodeID != id {
		return out, 502, nil
	}
	var options []*Plan
	unique := map[string]bool{}
	for _, st := range pb.Streams {
		if st.URL == "" || st.HLS || st.Dash {
			continue
		}
		v := g.variant(pb, st)
		level := 3
		if !q.ForceTranscode && q.compatible(v) {
			level = 2
			if !v.Protected && v.Container == "mp4" {
				level = 1
			}
		}
		if level == 3 && !q.Capabilities.NativeHLS && !q.Capabilities.HlsJS {
			continue
		}
		if !unique[v.Quality] {
			out.Qualities = append(out.Qualities, v.Quality)
			unique[v.Quality] = true
		}
		options = append(options, &Plan{v: v, level: level, url: st.URL, expires: pb.ExpiresAt})
	}
	if len(options) == 0 {
		return out, 422, nil
	}
	sort.SliceStable(options, func(i, j int) bool {
		a, b := options[i], options[j]
		if (a.v.Quality == q.PreferredQuality) != (b.v.Quality == q.PreferredQuality) {
			return a.v.Quality == q.PreferredQuality
		}
		if a.level != b.level {
			return a.level < b.level
		}
		if a.v.Height != b.v.Height {
			return a.v.Height > b.v.Height
		}
		return a.v.Bitrate > b.v.Bitrate
	})
	p := options[0]
	meta, _ := json.Marshal(p.v)
	if len(p.url)+len(meta)+512 > g.cfg.PlanKB<<10 {
		return out, 502, nil
	}
	token := store.ID()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.plans) >= g.cfg.Plans {
		return out, 429, nil
	}
	p.last = time.Now()
	g.plans[token] = p
	out.Quality = p.v.Quality
	out.Duration = pb.DurationSeconds
	out.Mode = "mp4"
	out.URL = "/api/stream/" + token
	out.Video = p.v.Video
	audio := p.v.Audio
	if p.level > 1 {
		url := "/api/playback/" + token + "/prepare"
		out.Prepare = &url
	}
	if p.level == 3 {
		out.Mode = "hls"
		out.URL = "/api/hls/" + token + "/index.m3u8"
		out.Video = "h264"
		if audio != "none" {
			audio = "aac"
		}
	}
	if audio != "" && audio != "none" {
		out.Audio = &audio
	}
	return out, 200, nil
}
func (g *Gateway) updated(ctx context.Context, v variant) (string, int64, int) {
	pb, err := g.src.Playback(ctx, v.ID, true)
	if errors.Is(err, hongguo.ErrBusy) {
		return "", 0, 429
	}
	if err != nil || pb == nil {
		return "", 0, 502
	}
	for _, st := range pb.Streams {
		if !st.HLS && !st.Dash && g.variant(pb, st) == v {
			return st.URL, pb.ExpiresAt, 0
		}
	}
	return "", 0, 409
}
