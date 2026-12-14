package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr, Data, Cache, Origin                                                                  string
	Dev                                                                                        bool
	Entries, MemoryMB, PlayMB, API, Queue, Sessions, SessionKB, Plans, PlanKB                  int
	Streams, Jobs, Waiting, Transcodes, Images, ImageQueue, InputMB, TempMB, DiskMB, ReserveMB int
	Idle, StreamIdle                                                                           time.Duration
}

func Origin(raw string, dev bool) string {
	u, e := url.Parse(raw)
	if e != nil || u.User != nil || u.Hostname() == "" || u.Path != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") || strings.HasSuffix(raw, ":") {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if dev {
		ip := net.ParseIP(host)
		if u.Scheme != "http" || (host != "localhost" && !ip.IsPrivate() && !ip.IsLoopback()) {
			return ""
		}
		if port == "" {
			port = "80"
		}
	} else {
		if u.Scheme != "https" {
			return ""
		}
		if port == "" {
			port = "443"
		}
	}
	n, e := strconv.Atoi(port)
	if e != nil || n < 1 || n > 65535 {
		return ""
	}
	return u.Scheme + "://" + net.JoinHostPort(host, strconv.Itoa(n))
}
func Load() (Config, error) {
	var c Config
	var err error
	env := func(name, def string) string {
		if v := os.Getenv(name); v != "" {
			return v
		}
		return def
	}
	c.Addr = env("LISTEN_ADDR", "127.0.0.1:8080")
	c.Data = env("DATA_DIR", "./hgweb-data")
	c.Cache = env("CACHE_DIR", "./hgweb-cache")
	c.Dev, err = strconv.ParseBool(env("DEV_INSECURE_COOKIE", "false"))
	if err != nil {
		return c, fmt.Errorf("invalid DEV_INSECURE_COOKIE")
	}
	c.Origin = Origin(os.Getenv("PUBLIC_ORIGIN"), c.Dev)
	if c.Origin == "" {
		return c, fmt.Errorf("invalid PUBLIC_ORIGIN for cookie mode")
	}
	number := func(name string, d int) int {
		n, e := strconv.Atoi(env(name, strconv.Itoa(d)))
		if e != nil || n <= 0 || n > 1<<20 {
			err = fmt.Errorf("invalid %s", name)
		}
		return n
	}
	duration := func(name, def string) time.Duration {
		v, e := time.ParseDuration(env(name, def))
		if e != nil || v <= 0 {
			err = fmt.Errorf("invalid %s", name)
		}
		return v
	}
	c.Entries = number("UPSTREAM_CACHE_MAX_ENTRIES", 2048)
	c.MemoryMB = number("UPSTREAM_CACHE_MAX_MB", 64)
	c.PlayMB = number("PLAYBACK_METADATA_MAX_MB", 16)
	c.API = number("MAX_UPSTREAM_REQUESTS", 8)
	c.Queue = number("SERIES_WRITE_QUEUE", 256)
	c.Sessions = number("MAX_CATALOG_SESSIONS", 128)
	c.SessionKB = number("CATALOG_SESSION_MAX_KIB", 128)
	c.Plans = number("MAX_PLAYBACK_PLANS", 256)
	c.PlanKB = number("PLAYBACK_PLAN_MAX_KIB", 8)
	c.Idle = duration("PLAYBACK_PLAN_IDLE_TIMEOUT", "10m")
	c.Streams = number("MAX_DIRECT_STREAMS", 8)
	c.StreamIdle = duration("DIRECT_STREAM_IDLE_TIMEOUT", "30s")
	c.Jobs = number("MAX_MEDIA_JOBS", 2)
	c.Waiting = number("MAX_MEDIA_QUEUE", 4)
	c.Transcodes = number("MAX_TRANSCODE_JOBS", 1)
	c.Images = number("MAX_IMAGE_FETCHES", 6)
	c.ImageQueue = number("MAX_IMAGE_QUEUE", 24)
	c.InputMB = number("MEDIA_MAX_INPUT_MB", 64)
	c.TempMB = number("CACHE_TMP_INPUT_MAX_MB", 256)
	c.DiskMB = number("CACHE_MAX_MB", 4096)
	c.ReserveMB = number("DATA_DISK_MIN_FREE_MB", 2048)
	if c.Transcodes > min(c.Jobs, 2) || c.PlayMB > c.MemoryMB || c.InputMB > c.TempMB {
		err = fmt.Errorf("inconsistent resource limits")
	}
	return c, err
}
