package media

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"hgweb/internal/config"
	"hgweb/internal/store"
)

type asset struct {
	key, path        string
	refs             int
	bytes, input     int64
	building, failed bool
	touched          time.Time
}
type disk struct {
	mu                                       sync.Mutex
	dir, data                                string
	budget, temporary, reserve, used, inputs int64
	assets                                   map[*asset]bool
}

func openDisk(cfg config.Config) (*disk, error) {
	dir, err := filepath.Abs(cfg.Cache)
	if err != nil {
		return nil, err
	}
	data, err := filepath.Abs(cfg.Data)
	if err != nil {
		return nil, err
	}
	if dir == data {
		return nil, errors.New("separate CACHE_DIR and DATA_DIR required")
	}
	dir = filepath.Join(dir, "hgweb-v1")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	d := &disk{dir: dir, data: data, budget: int64(cfg.DiskMB) << 20, temporary: int64(cfg.TempMB) << 20, reserve: int64(cfg.ReserveMB) << 20, assets: map[*asset]bool{}}
	// Process-local playback IDs expire on restart. Reclaim only directories
	// created by this service, never arbitrary entries on the mounted volume.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, f := range entries {
		if f.IsDir() && strings.HasPrefix(f.Name(), "job-") && len(f.Name()) == 44 {
			if err = os.RemoveAll(filepath.Join(dir, f.Name())); err != nil {
				return nil, err
			}
		}
	}
	return d, nil
}
func free(path string) (int64, int32) {
	var s unix.Statfs_t
	if unix.Statfs(path, &s) != nil {
		return -1, 0
	}
	return int64(s.Bavail) * int64(s.Bsize), int32(s.Fsid.Val[0])
}
func (d *disk) fits(n int64) bool {
	if d.used+n > d.budget {
		return false
	}
	cache, c := free(d.dir)
	data, b := free(d.data)
	remaining := n
	for a := range d.assets {
		if a.building {
			remaining += a.bytes
		}
	}
	if b == c {
		data -= remaining
	}
	return cache >= remaining && data >= d.reserve
}
func (d *disk) drop(a *asset) bool {
	if a.refs > 0 || a.building {
		return false
	}
	if err := os.RemoveAll(a.path); err != nil {
		return false
	}
	delete(d.assets, a)
	d.used -= a.bytes
	return true
}
func (d *disk) allocate(key string, input, output int64) (*asset, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var victims []*asset
	for a := range d.assets {
		if a.key == key && !a.failed && !a.building {
			a.touched = time.Now()
			return a, false
		}
		if !a.building && a.refs == 0 && time.Since(a.touched) > 30*time.Second {
			victims = append(victims, a)
		}
	}
	if d.inputs+input > d.temporary {
		return nil, false
	}
	n := input + output
	if !d.fits(n) {
		sort.Slice(victims, func(i, j int) bool { return victims[i].touched.Before(victims[j].touched) })
		for _, v := range victims {
			d.drop(v)
			if d.fits(n) {
				break
			}
		}
		if !d.fits(n) {
			return nil, false
		}
	}
	a := &asset{key: key, path: filepath.Join(d.dir, "job-"+store.ID()), building: true, bytes: n, input: input}
	if os.Mkdir(a.path, 0700) != nil {
		return nil, false
	}
	d.assets[a] = true
	d.used += n
	d.inputs += input
	return a, true
}
func (d *disk) finish(a *asset, success bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.inputs -= a.input
	a.building = false
	a.failed = !success
	if !success {
		d.drop(a)
		return
	}
	d.used -= a.bytes
	a.bytes = usage(a.path)
	d.used += a.bytes
	a.touched = time.Now()
}
func usage(path string) int64 {
	var size int64
	files, _ := os.ReadDir(path)
	for _, entry := range files {
		if f, e := entry.Info(); e == nil {
			size += f.Size()
		}
	}
	return size
}
func (d *disk) pin(a *asset) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.assets[a]; !ok || a.failed {
		return false
	}
	a.refs++
	return true
}
func (d *disk) release(a *asset) {
	d.mu.Lock()
	defer d.mu.Unlock()
	a.refs--
	a.touched = time.Now()
	if a.failed {
		d.drop(a)
	}
}
func (d *disk) maintain() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for a := range d.assets {
		if a.failed || time.Since(a.touched) > 24*time.Hour {
			d.drop(a)
		}
	}
	slog.Info("disk", "reserved_and_used", d.used, "temporary", d.inputs)
}

func (d *disk) hit(key string) *asset {
	d.mu.Lock()
	defer d.mu.Unlock()
	for a := range d.assets {
		if a.key == key && !a.failed && !a.building {
			a.touched = time.Now()
			return a
		}
	}
	return nil
}
func (d *disk) valid(a *asset) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.assets[a] && !a.failed
}
