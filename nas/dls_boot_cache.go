package nas

import (
	"os"
	"sync"
	"syscall"
	"time"
	"wwfc/common"
)

// In-memory cache for the stage-0 manifest and parts (ops audit 2026-12-02): a console asks "boot" up to 14x in 2 min
// and re-downloads every part each session, so the files are read from disk once and re-used while the file is
// unchanged (same inode via os.SameFile, same size and mtime; uploads install by atomic rename, so a new upload is a
// new inode). The returned slices are shared: callers must not modify them.
type bootCacheEntry struct {
	fi   os.FileInfo
	data []byte
}

const (
	bootCacheMaxBytes   = 32 << 20
	bootCacheMaxEntries = 256
)

var bootCache = struct {
	sync.Mutex
	m     map[string]bootCacheEntry
	bytes int
}{m: map[string]bootCacheEntry{}}

// readBootFile is common.ReadRegularFile through the cache. A change on disk (or a missing file) is seen on the next call.
func readBootFile(path string, max int64) ([]byte, error) {
	f, err := common.OpenRegular(path)
	if err != nil {
		bootCacheDrop(path)
		return nil, err
	}
	fi, err := f.Stat()
	f.Close()
	if err != nil {
		return nil, err
	}
	bootCache.Lock()
	e, ok := bootCache.m[path]
	bootCache.Unlock()
	if ok && os.SameFile(e.fi, fi) && e.fi.Size() == fi.Size() && e.fi.ModTime().Equal(fi.ModTime()) && ctimeOf(e.fi) == ctimeOf(fi) {
		return e.data, nil
	}
	data, err := common.ReadRegularFile(path, max)
	if err != nil {
		return nil, err
	}
	// The file may have been replaced between Stat and read; a stale entry is then caught by the next Stat compare
	// (the new inode differs), so storing the old fi with the new data is only a miss, never a wrong hit.
	if int64(len(data)) == fi.Size() {
		bootCacheStore(path, bootCacheEntry{fi, data})
	}
	return data, nil
}

func bootCacheStore(path string, e bootCacheEntry) {
	bootCache.Lock()
	defer bootCache.Unlock()
	if old, ok := bootCache.m[path]; ok {
		bootCache.bytes -= len(old.data)
		delete(bootCache.m, path)
	}
	if bootCache.bytes+len(e.data) > bootCacheMaxBytes || len(bootCache.m) >= bootCacheMaxEntries {
		clear(bootCache.m)
		bootCache.bytes = 0
	}
	bootCache.m[path] = e
	bootCache.bytes += len(e.data)
}

func bootCacheDrop(path string) {
	bootCache.Lock()
	defer bootCache.Unlock()
	if old, ok := bootCache.m[path]; ok {
		bootCache.bytes -= len(old.data)
		delete(bootCache.m, path)
	}
}

// bootRepeat counts identical "boot" answers per player tag + file in a sliding window, only to keep the log readable
// and to flag a console that loops (one Warn on the crossing). The answer itself is never changed: the client treats a
// short or NONE body as "no package" / a failed fetch (stage0_net.c boot_done), so refusing would unhold its menu.
const (
	bootRepeatWindow = 2 * time.Minute
	bootRepeatQuiet  = 3 // Info lines per window per player+file; later ones go to Debug
)

var bootRepeat = struct {
	sync.Mutex
	m map[string]*bootRepeatState
}{m: map[string]*bootRepeatState{}}

type bootRepeatState struct {
	start time.Time
	n     int
}

// bootRepeatCount returns how many identical answers this key got in the current window (including this one).
func bootRepeatCount(key string, now time.Time) int {
	bootRepeat.Lock()
	defer bootRepeat.Unlock()
	if len(bootRepeat.m) > 4096 {
		for k, s := range bootRepeat.m {
			if now.Sub(s.start) > bootRepeatWindow {
				delete(bootRepeat.m, k)
			}
		}
	}
	s := bootRepeat.m[key]
	if s == nil || now.Sub(s.start) > bootRepeatWindow {
		s = &bootRepeatState{start: now}
		bootRepeat.m[key] = s
	}
	s.n++
	return s.n
}

// ctimeOf: the inode change time (an in-place write that restores the mtime, e.g. touch -r or cp -p, still moves it).
func ctimeOf(fi os.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ctim.Nano()
	}
	return 0
}
