package check

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/beilunyang/openhongguo/sdk"
	"github.com/beilunyang/openhongguo/sdk/model"
)

const Timeout = 15 * time.Second

var episodeID = regexp.MustCompile("^[1-9][0-9]{3,24}$")

func ReadIDs(src io.Reader) ([]string, error) {
	var ids []string
	seen := map[string]bool{}
	sc := bufio.NewScanner(src)
	for sc.Scan() {
		id := strings.TrimSpace(sc.Text())
		if id == "" {
			continue
		}
		if !episodeID.MatchString(id) || seen[id] || len(ids) == 20 {
			return nil, errors.New("expected distinct numeric episode IDs (4–25 digits)")
		}
		ids = append(ids, id)
		seen[id] = true
	}
	if sc.Err() != nil || (len(ids) != 1 && len(ids) != 20) {
		return nil, errors.New("provide one episode for smoke testing or exactly 20 for the upstream check")
	}
	return ids, nil
}

type resolver interface {
	ResolvePlayback(context.Context, string, sdk.PlaybackOptions) (*model.Playback, error)
}

type Runner struct {
	catalog              *sdk.Client
	clients              [3]resolver
	media                *http.Client
	mode                 string
	apiProxy, mediaProxy bool
}

type Variant struct {
	Codec      string `json:"codec"`
	SDKCodec   string `json:"sdk_codec,omitempty"`
	Container  string `json:"container"`
	Protection string `json:"protection"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
}

type Sample struct {
	Index     int       `json:"index"`
	Lane      int       `json:"lane"`
	API       string    `json:"api"`
	CDN       string    `json:"cdn"`
	Failure   string    `json:"failure,omitempty"`
	ElapsedMS int64     `json:"elapsed_ms"`
	Selected  *Variant  `json:"selected,omitempty"`
	Variants  []Variant `json:"variants,omitempty"`
}

type Group struct {
	Name     string         `json:"name"`
	Samples  []Sample       `json:"samples"`
	Success  int            `json:"success"`
	Rate     float64        `json:"success_rate"`
	Failures map[string]int `json:"failures"`
}

type Report struct {
	Started        time.Time `json:"started_utc"`
	Signer         string    `json:"signer"`
	APIProxy       bool      `json:"api_proxy"`
	MediaProxy     bool      `json:"media_proxy"`
	Groups         []Group   `json:"groups"`
	Success        int       `json:"success"`
	UpstreamPassed bool      `json:"upstream_passed"`
}

func describe(s model.Stream) Variant {
	v := Variant{Width: s.Width, Height: s.Height, Container: "unknown", Protection: "clear", Codec: "unknown"}
	switch strings.ToLower(s.Codec) {
	case "bytevc1", "bytevc2":
		v.SDKCodec = strings.ToLower(s.Codec)
	case "h264", "h.264", "avc", "avc1":
		v.Codec = "h264"
	case "h265", "h.265", "hevc", "hev1", "hvc1":
		v.Codec = "hevc"
	case "h266", "h.266", "vvc", "vvc1":
		v.Codec = "vvc"
	}
	if s.Protected || s.Encryption != "" {
		v.Protection = "protected"
	}
	if s.Encryption == "cenc-aes-ctr" {
		v.Protection = "cenc-aes-ctr"
	}
	if s.HLS {
		v.Container = "hls"
	} else if s.Dash {
		v.Container = "dash"
	}
	return v
}

func classify(err error) string {
	switch {
	case errors.Is(err, sdk.ErrSignerUnavailable):
		return "signer"
	case errors.Is(err, sdk.ErrSignatureRejected):
		return "signature"
	case errors.Is(err, sdk.ErrAnonymousLimited):
		return "empty"
	case errors.Is(err, sdk.ErrRateLimited):
		return "rate_limit"
	case errors.Is(err, sdk.ErrAuthenticationRequired), errors.Is(err, sdk.ErrContentUnavailable), errors.Is(err, sdk.ErrChallengeRequired), errors.Is(err, sdk.ErrDeviceRejected):
		return "access"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "api"
	}
}

// Verify a bounded ISO BMFF prefix. A successful status or a CDN error
// page with a video Content-Type is insufficient evidence.
func mp4Codec(header []byte) string {
	// Encrypted MP4 uses a frma box to identify the original sample format.
	// Inspect clear container metadata only, never infer a codec from resolution.
	for _, item := range []struct{ tag, codec string }{
		{"hvc1", "hevc"}, {"hev1", "hevc"}, {"avc1", "h264"}, {"avc3", "h264"}, {"vvc1", "vvc"}, {"vvi1", "vvc"},
	} {
		if bytes.Contains(header, []byte("frma"+item.tag)) {
			return item.codec
		}
	}
	return "unknown"
}

func probe(ctx context.Context, c *http.Client, raw string, selected *Variant) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil || req.URL.Hostname() == "" || req.URL.User != nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return "invalid_url"
	}
	req.Header.Set("Range", "bytes=0-4095")
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := c.Do(req)
	if err != nil {
		return "network"
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 206 {
		return "http_error"
	}
	if resp.StatusCode == 206 && !strings.HasPrefix(resp.Header.Get("Content-Range"), "bytes 0-") {
		return "bad_range"
	}
	buf, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil || len(buf) < 512 {
		return "short_body"
	}
	size := binary.BigEndian.Uint32(buf[:4])
	if size < 16 || int(size) > len(buf) || string(buf[4:8]) != "ftyp" {
		return "invalid_media"
	}
	if codec := mp4Codec(buf); codec != "unknown" {
		selected.Codec = codec
	}
	if selected.Codec == "unknown" && selected.SDKCodec != "" {
		selected.Codec = selected.SDKCodec
	}
	return "ok"
}

func (r *Runner) runOne(parent context.Context, lane, index int, id string) (s Sample) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(parent, Timeout)
	defer cancel()
	s = Sample{Index: index, Lane: lane, API: "failed", CDN: "skipped"}
	defer func() {
		s.ElapsedMS = time.Since(start).Milliseconds()
		if ctx.Err() != nil || time.Since(start) >= Timeout {
			s.Failure = "timeout"
			if errors.Is(ctx.Err(), context.Canceled) {
				s.Failure = "cancelled"
			}
			if s.CDN != "skipped" {
				s.CDN = s.Failure
			} else {
				s.API = s.Failure
			}
		}
	}()
	pb, err := r.clients[lane].ResolvePlayback(ctx, id, sdk.PlaybackOptions{})
	if err != nil && !errors.Is(err, sdk.ErrDRMProtected) {
		s.Failure = classify(err)
		return
	}
	if pb == nil || pb.EpisodeID != id || len(pb.Streams) == 0 {
		s.Failure = "empty"
		return
	}
	s.API = "ok"
	var files model.Playback
	for _, st := range pb.Streams {
		if strings.TrimSpace(st.URL) == "" {
			continue
		}
		v := describe(st)
		s.Variants = append(s.Variants, v)
		if !st.HLS && !st.Dash {
			files.Streams = append(files.Streams, st)
		}
	}
	if len(s.Variants) == 0 {
		s.Failure = "empty"
		s.API = "failed"
		return
	}
	chosen, err := files.Select("best")
	if err != nil {
		s.Failure = "unsupported"
		return
	}
	v := describe(chosen)
	s.Selected = &v
	s.CDN = probe(ctx, r.media, chosen.URL, &v)
	if s.CDN != "ok" {
		s.Failure = "cdn"
		return
	}
	v.Container = "mp4"
	return
}

func (r *Runner) Run(ctx context.Context, ids []string) Report {
	out := Report{Started: time.Now().UTC(), Signer: r.mode, APIProxy: r.apiProxy, MediaProxy: r.mediaProxy}
	samples := make([]Sample, len(ids))
	run := func(lane, lo, hi int) {
		for i := lo; i < hi; i++ {
			if ctx.Err() != nil {
				samples[i] = Sample{Index: i + 1, Lane: lane, API: "skipped", CDN: "skipped", Failure: "cancelled"}
				continue
			}
			samples[i] = r.runOne(ctx, lane, i+1, ids[i])
		}
	}
	record := func(name string, rows []Sample) {
		g := Group{Name: name, Samples: rows, Failures: map[string]int{"empty": 0, "timeout": 0, "cdn": 0}}
		for _, s := range rows {
			if s.Failure == "" {
				g.Success++
			} else {
				g.Failures[s.Failure]++
			}
		}
		g.Rate = float64(g.Success) / float64(len(rows))
		out.Success += g.Success
		out.Groups = append(out.Groups, g)
	}
	if len(ids) == 1 {
		run(0, 0, 1)
		record("smoke", samples)
		return out
	}
	run(0, 0, 10)
	record("serial", samples[:10])
	var wg sync.WaitGroup
	for lane := 1; lane <= 2; lane++ {
		wg.Add(1)
		go func() { defer wg.Done(); run(lane, 5+5*lane, 10+5*lane) }()
	}
	wg.Wait()
	record("parallel", samples[10:])
	out.UpstreamPassed = out.Success >= 19 && ctx.Err() == nil
	return out
}

// SeriesIDs takes the first 20 distinct playable entries in upstream order.
// Never try to resolve entries the catalog marks as unavailable.
func (r *Runner) SeriesIDs(ctx context.Context, series string) ([]string, error) {
	if !episodeID.MatchString(series) {
		return nil, errors.New("invalid series ID")
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	page, err := r.catalog.ListEpisodes(ctx, series, sdk.EpisodeOptions{})
	if err != nil {
		return nil, errors.New("series lookup failed: " + classify(err))
	}
	return selectEpisodes(page.Items)
}

func selectEpisodes(rows []model.Episode) ([]string, error) {
	seen := map[string]bool{}
	var ids []string
	for _, ep := range rows {
		if !ep.Playable || !episodeID.MatchString(ep.ID) || seen[ep.ID] {
			continue
		}
		ids = append(ids, ep.ID)
		seen[ep.ID] = true
		if len(ids) == 20 {
			return ids, nil
		}
	}
	return nil, errors.New("fewer than 20 playable episodes; use -episodes with authorized IDs")
}
