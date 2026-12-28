package replayvideo

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"wwfc/common"
	"wwfc/ffcmatch"
	"wwfc/logging"
)

// States of a job.
const (
	Waiting   = "waiting"
	Rendering = "rendering"
	Ready     = "ready"
	Failed    = "failed"
	Expired   = "expired"
)

// Versions of a video: without and with the time the players took to think. One job makes both; the renderer needs one run for them.
var Versions = []string{"nogaps", "gaps"}

const (
	maxAttempts = 3
	waitMax     = 7 * 24 * time.Hour // nobody made it: given up
	doneAgain   = 15 * time.Minute   // a "done" whose answer was lost can be repeated this long
	keepNote    = 48 * time.Hour     // an expired or failed job is remembered this long
	cleanEvery  = 3 * time.Minute
	freeMin     = 2 << 30 // the disk keeps this much for everything else
	mb          = 1 << 20
	queueName   = "queue.json"
)

var (
	ErrOff     = errors.New("off")
	ErrFull    = errors.New("queue full")
	ErrLimit   = errors.New("daily limit of a player")
	ErrDay     = errors.New("daily limit of all players")
	ErrLease   = errors.New("no such lease")
	ErrBusy    = errors.New("another upload is running")
	ErrOffset  = errors.New("not the next piece")
	ErrJob     = errors.New("no such job, or not in that state")
	ErrTooBig  = errors.New("too big")
	ErrRoom    = errors.New("no room")
	ErrVersion = errors.New("unknown version")
	ErrFile    = errors.New("not the announced file")
	ErrPiece   = errors.New("not the announced piece")
	ErrSave    = errors.New("not saved")
)

// PieceMax is the size of one piece of an upload.
const PieceMax = 8 << 20

// Settings of the moment (ffc_match.json, read live).
type Settings struct {
	On                            bool
	JP                            bool // also battles with a player on the Japanese version
	Keep                          time.Duration
	MaxBytes, FileBytes           int64
	PerDay, PerPlayer, MaxWaiting int
	Lease                         time.Duration // a job whose worker says nothing for this long goes back to the queue
	Downloads, DownsEach          int
	BytesPerSec                   int64
}

func clamp(v, lo, hi int) int { return min(max(v, lo), hi) }

// Current reads the settings.
func Current() Settings {
	c := ffcmatch.GetConfig()
	return Settings{On: c.ReplayVideos, JP: c.ReplayVideoJP, Keep: time.Duration(clamp(c.ReplayVideoHours, 1, 24*30)) * time.Hour,
		MaxBytes: int64(clamp(c.ReplayVideoMaxMB, 1, 1<<20)) * mb, FileBytes: int64(clamp(c.ReplayVideoFileMB, 1, 2000)) * mb,
		PerDay: max(c.ReplayVideoPerDay, 0), PerPlayer: max(c.ReplayVideoPerPlayer, 0), Lease: time.Duration(clamp(c.ReplayVideoLeaseHours, 1, 48)) * time.Hour, MaxWaiting: max(c.ReplayVideoWaiting, 0),
		Downloads: clamp(c.ReplayVideoDownloads, 1, 100), DownsEach: clamp(c.ReplayVideoDownloadsEach, 1, 100),
		BytesPerSec: int64(clamp(c.ReplayVideoKBPerSec, 50, 1<<20)) << 10}
}

// Asked is a player who wants the video.
type Asked struct {
	Who string    `json:"who"` // Discord account
	At  time.Time `json:"at"`
}

// Job is one battle's video.
type Job struct {
	ID       string            `json:"id"`  // in the link; only the players get it
	Key      string            `json:"key"` // names the job for the worker, the files and the log
	Record   string            `json:"record"`
	Battle   int               `json:"battle"`
	Names    [2]string         `json:"names"`
	Started  time.Time         `json:"started"`
	State    string            `json:"state"`
	Asked    []Asked           `json:"asked"`
	Created  time.Time         `json:"created"`
	Code     string            `json:"code,omitempty"` // signs the uploads while the job is being made
	LeaseEnd time.Time         `json:"lease_end,omitzero"`
	Attempts int               `json:"attempts,omitempty"`
	Why      string            `json:"why,omitempty"`
	Finished time.Time         `json:"finished,omitzero"` // ready, failed or expired
	Expires  time.Time         `json:"expires,omitzero"`
	Files    map[string]int64  `json:"files,omitempty"`    // version -> size
	Sums     map[string]string `json:"sums,omitempty"`     // version -> SHA-256 of the file
	OldCode  string            `json:"old_code,omitempty"` // of a ready job: "done" may be said again for doneAgain
	Parts    map[string]Part   `json:"parts,omitempty"`    // versions that are on their way in
	View     int               `json:"view"`               // whose side the video shows: index in Names
}

// Part is a file that arrives in pieces.
type Part struct {
	Size int64  `json:"size"`
	Have int64  `json:"have"`
	Sum  string `json:"sum"` // SHA-256 of the whole file
}

func (j *Job) clone() Job {
	c := *j
	c.Asked = slices.Clone(j.Asked)
	c.Files = map[string]int64{}
	for k, v := range j.Files {
		c.Files[k] = v
	}
	c.Parts, c.Sums = maps.Clone(j.Parts), maps.Clone(j.Sums)
	return c
}

func (j *Job) open() bool { return j.State == Waiting || j.State == Rendering }

// Store is the queue and the directory of the files. Everything in the directory that has one of its file names is its own.
type Store struct {
	Dir      string
	Settings func() Settings
	Now      func() time.Time
	Free     func(dir string) (int64, error) // free bytes of the disk

	mu        sync.Mutex
	loaded    bool
	jobs      []*Job // oldest first
	uploading bool   // a piece is being written
}

// Videos is the server's own store. state/ is one of the directories the service may write to.
var Videos = &Store{Dir: filepath.Join("state", "replay-videos"), Settings: Current, Now: time.Now, Free: diskFree}

func diskFree(dir string) (int64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail) * s.Bsize, nil
}

var (
	idForm   = regexp.MustCompile(`^[a-z2-7]{26}$`)
	fileForm = regexp.MustCompile(`^[0-9a-f]{16}-(?:nogaps|gaps)\.mp4(?:\.part)?$`)
)

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:]))
}

func newKey() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Store) file(j *Job, version string) string {
	return filepath.Join(s.Dir, j.Key+"-"+version+".mp4")
}

// load reads the queue once. Under mu.
func (s *Store) load() {
	if s.loaded {
		return
	}
	s.loaded = true
	path := filepath.Join(s.Dir, queueName)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var jobs []*Job
	if err == nil {
		err = json.Unmarshal(b, &jobs)
	}
	if err != nil {
		logging.Error("VIDEO", "The queue can't be read, starting an empty one:", err)
		_ = os.Rename(path, path+".bad")
		return
	}
	for _, j := range jobs {
		if j != nil && idForm.MatchString(j.ID) && fileForm.MatchString(j.Key+"-gaps.mp4") {
			s.jobs = append(s.jobs, j)
		}
	}
}

// save writes the queue. Under mu.
func (s *Store) save() error {
	b, err := json.Marshal(s.jobs)
	if err == nil {
		err = os.MkdirAll(s.Dir, 0o700)
	}
	path := filepath.Join(s.Dir, queueName)
	if err == nil {
		err = os.WriteFile(path+".tmp", b, 0o600)
	}
	if err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		logging.Error("VIDEO", "The queue was not saved:", err)
		return ErrSave
	}
	return nil
}

// drop deletes a job's files. Under mu.
func (s *Store) drop(j *Job) {
	for v := range j.Files {
		if err := os.Remove(s.file(j, v)); err != nil && !errors.Is(err, os.ErrNotExist) {
			logging.Error("VIDEO", "A file was not deleted:", err)
		}
	}
	for v := range j.Parts {
		_ = os.Remove(s.file(j, v) + ".part")
	}
	j.Files, j.Parts, j.Sums = nil, nil, nil
}

func (s *Store) finish(j *Job, state, why string) {
	j.State, j.Why, j.Code, j.LeaseEnd = state, why, "", time.Time{}
	j.Finished = s.Now().UTC()
	if state != Ready {
		s.drop(j)
		return
	}
	files, sums := j.Files, j.Sums // a version that never arrived in full is left out
	j.Files = nil
	s.drop(j)
	j.Files, j.Sums = files, sums
}

// sweep moves on everything whose time has come. Under mu; reports a change.
func (s *Store) sweep() (changed bool) {
	now := s.Now()
	for _, j := range s.jobs {
		switch {
		case j.State == Rendering && now.After(j.LeaseEnd):
			changed = true
			s.drop(j)
			if j.Attempts >= maxAttempts {
				s.finish(j, Failed, "its video never came")
			} else {
				j.State, j.Code, j.LeaseEnd = Waiting, "", time.Time{}
			}
			logging.Warn("VIDEO", "Job", j.Key, "got no video in time:", j.State)
		case j.State == Waiting && now.Sub(j.Created) > waitMax:
			changed = true
			s.finish(j, Failed, "nobody made it")
		case j.State == Ready && !now.Before(j.Expires):
			changed = true
			s.finish(j, Expired, "")
		}
	}
	n := len(s.jobs)
	s.jobs = slices.DeleteFunc(s.jobs, func(j *Job) bool {
		return (j.State == Failed || j.State == Expired) && now.Sub(j.Finished) > keepNote
	})
	return changed || len(s.jobs) != n
}

// Clean ends what is over and deletes files that belong to no job.
func (s *Store) Clean() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	changed := s.sweep()
	keep := map[string]bool{}
	for _, j := range s.jobs {
		for v := range j.Files {
			p := s.file(j, v)
			if st, err := os.Lstat(p); err != nil || !st.Mode().IsRegular() || st.Size() != j.Files[v] {
				logging.Warn("VIDEO", "A file of job", j.Key, "is gone or changed")
				delete(j.Files, v)
				changed = true
				continue
			}
			keep[filepath.Base(p)] = true
		}
		for v := range j.Parts {
			keep[filepath.Base(s.file(j, v))+".part"] = true
		}
		if j.State == Ready && len(j.Files) == 0 {
			s.finish(j, Expired, "")
			changed = true
		}
	}
	if es, err := os.ReadDir(s.Dir); err == nil {
		for _, e := range es {
			if e.Type().IsRegular() && fileForm.MatchString(e.Name()) && !keep[e.Name()] {
				if err := os.Remove(filepath.Join(s.Dir, e.Name())); err != nil {
					logging.Error("VIDEO", "A file was not deleted:", err)
				}
			}
		}
	}
	if changed {
		_ = s.save()
	}
}

// Run cleans now and every few minutes, also while the feature is off, until stop is closed.
func (s *Store) Run(stop <-chan struct{}) {
	t := time.NewTicker(cleanEvery)
	defer t.Stop()
	for {
		s.Clean()
		select {
		case <-t.C:
		case <-stop:
			return
		}
	}
}

// ahead is the number of open jobs before j.
func (s *Store) ahead(j *Job) (n int) {
	for _, o := range s.jobs {
		if o == j {
			break
		}
		if o.open() {
			n++
		}
	}
	return n
}

// Request asks for the video of a battle. A battle that has a job already gets no second one, whoever asks.
func (s *Store) Request(who string, e Entry) (Job, int, error) {
	cfg := s.Settings()
	if !cfg.On {
		return Job{}, 0, ErrOff
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.sweep()
	now := s.Now().UTC()
	open, own, all := 0, 0, 0
	dayStart, _ := common.CurrentServerDay().Bounds(now)
	for _, j := range s.jobs {
		if j.Record == e.Record && j.Battle == e.Battle && (j.open() || j.State == Ready) {
			if !slices.ContainsFunc(j.Asked, func(a Asked) bool { return a.Who == who }) {
				j.Asked = append(j.Asked, Asked{who, now})
				if err := s.save(); err != nil {
					j.Asked = j.Asked[:len(j.Asked)-1]
					return Job{}, 0, err
				}
			}
			return j.clone(), s.ahead(j), nil
		}
		if j.open() {
			open++
		}
		if j.State != Failed && len(j.Asked) > 0 && j.Asked[0].Who == who && now.Sub(j.Created) < 24*time.Hour {
			own++
		}
		if j.State != Failed && !j.Created.Before(dayStart) {
			all++
		}
	}
	switch {
	case own >= cfg.PerPlayer:
		return Job{}, 0, ErrLimit
	case all >= cfg.PerDay:
		return Job{}, 0, ErrDay
	case open >= cfg.MaxWaiting:
		return Job{}, 0, ErrFull
	}
	j := &Job{ID: newID(), Key: newKey(), Record: e.Record, Battle: e.Battle, Names: e.Names, View: e.View, Started: e.Started, State: Waiting,
		Asked: []Asked{{who, now}}, Created: now}
	s.jobs = append(s.jobs, j)
	if err := s.save(); err != nil {
		s.jobs = s.jobs[:len(s.jobs)-1]
		return Job{}, 0, err
	}
	logging.Notice("VIDEO", "Job", j.Key, "is waiting")
	return j.clone(), open, nil
}

// Left is how many new videos who may still ask for now, and how many everybody together until the next reset of the server day.
func (s *Store) Left(who string) (own, all int, reset time.Time) {
	cfg, now := s.Settings(), s.Now()
	own, all = cfg.PerPlayer, cfg.PerDay
	dayStart, reset := common.CurrentServerDay().Bounds(now)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	for _, j := range s.jobs {
		if j.State == Failed {
			continue
		}
		if len(j.Asked) > 0 && j.Asked[0].Who == who && now.Sub(j.Created) < 24*time.Hour {
			own--
		}
		if !j.Created.Before(dayStart) {
			all--
		}
	}
	return max(own, 0), max(all, 0), reset.UTC()
}

// Of is the newest job of a battle and how many are before it.
func (s *Store) Of(record string, battle int) (Job, int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.sweep()
	for i := len(s.jobs) - 1; i >= 0; i-- {
		if j := s.jobs[i]; j.Record == record && j.Battle == battle {
			return j.clone(), s.ahead(j), true
		}
	}
	return Job{}, 0, false
}

// Get is the job of a link. An expired one is not found.
func (s *Store) Get(id string) (Job, int, bool) {
	if !idForm.MatchString(id) || !s.Settings().On {
		return Job{}, 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.sweep()
	for _, j := range s.jobs {
		if j.ID == id && j.State != Expired {
			return j.clone(), s.ahead(j), true
		}
	}
	return Job{}, 0, false
}

// Open opens a ready video.
func (s *Store) Open(id, version string) (*os.File, Job, error) {
	j, _, ok := s.Get(id)
	if _, has := j.Files[version]; !ok || !has || j.State != Ready {
		return nil, Job{}, os.ErrNotExist
	}
	f, err := os.Open(s.file(&j, version))
	return f, j, err
}

// ---- making the videos

// leased is the job that is being made under key. Under mu.
func (s *Store) leased(key string) *Job {
	s.load()
	s.sweep()
	for _, j := range s.jobs {
		if j.Key == key && j.State == Rendering && j.Code != "" {
			return j
		}
	}
	return nil
}

// Take hands a waiting job to the operator, with a new code for its uploads. again: also a job that was taken already; the old code and
// what was uploaded with it are gone then.
func (s *Store) Take(key string, again bool) (Job, error) {
	cfg := s.Settings()
	if !cfg.On {
		return Job{}, ErrOff
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.sweep()
	for _, j := range s.jobs {
		if j.Key != key || j.State != Waiting && !(again && j.State == Rendering) {
			continue
		}
		if s.uploading {
			return Job{}, ErrBusy
		}
		s.drop(j)
		if j.State == Waiting {
			j.Attempts++
		}
		var b [32]byte
		_, _ = rand.Read(b[:])
		j.State, j.Code, j.LeaseEnd = Rendering, hex.EncodeToString(b[:]), s.Now().UTC().Add(cfg.Lease)
		if err := s.save(); err != nil {
			j.State, j.Code, j.LeaseEnd = Waiting, "", time.Time{}
			return Job{}, err
		}
		logging.Notice("VIDEO", "Job", j.Key, "is being made, attempt", j.Attempts)
		return j.clone(), nil
	}
	return Job{}, ErrJob
}

// GiveUp ends an open job from the operator's side.
func (s *Store) GiveUp(key, why string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.sweep()
	for _, j := range s.jobs {
		if j.Key == key && j.open() {
			if s.uploading {
				return ErrBusy
			}
			s.finish(j, Failed, why)
			return s.save()
		}
	}
	return ErrJob
}

// Making is the job of an upload request ("" as its code never fits a signature). For doneAgain that is also a job that has just
// become ready: its answers can be asked for again, but nothing can be changed any more.
func (s *Store) Making(key string) (Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.leased(key); j != nil {
		return j.clone(), true
	}
	for _, j := range s.jobs {
		if j.Key == key && j.State == Ready && j.OldCode != "" && s.Now().Sub(j.Finished) < doneAgain {
			c := j.clone()
			c.Code = j.OldCode
			return c, true
		}
	}
	return Job{}, false
}

// Beat gives a job its full time again.
func (s *Store) Beat(key, code string) error {
	lease := s.Settings().Lease
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.leased(key)
	if j == nil || j.Code != code {
		return ErrLease
	}
	j.LeaseEnd = s.Now().UTC().Add(lease)
	return s.save()
}

// Fail ends a job that can't be made.
func (s *Store) Fail(key, code, why string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.leased(key)
	if j == nil || j.Code != code {
		return ErrLease
	}
	if s.uploading {
		return ErrBusy
	}
	s.finish(j, Failed, why)
	logging.Warn("VIDEO", "Job", j.Key, "failed:", logging.SafeValue(why))
	return s.save()
}

// Done shows the video; at least one version has to be there. Said again, it gives the same answer.
func (s *Store) Done(key, code string) (time.Time, error) {
	keep := s.Settings().Keep
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.leased(key)
	if j == nil {
		for _, o := range s.jobs {
			if o.Key == key && o.State == Ready && code != "" && o.OldCode == code && s.Now().Sub(o.Finished) < doneAgain {
				return o.Expires, nil
			}
		}
	}
	if j == nil || j.Code != code {
		return time.Time{}, ErrLease
	}
	if s.uploading {
		return time.Time{}, ErrBusy
	}
	if len(j.Files) == 0 {
		return time.Time{}, ErrFile
	}
	s.finish(j, Ready, "")
	j.OldCode, j.Expires = code, j.Finished.Add(keep)
	logging.Notice("VIDEO", "Job", j.Key, "is ready")
	return j.Expires, s.save()
}

// room deletes the oldest ready videos until need more bytes fit under the limit of all videos. Under mu.
func (s *Store) room(need, limit int64) error {
	for _, o := range s.jobs {
		for _, n := range o.Files {
			need += n
		}
		for _, p := range o.Parts {
			need += p.Size
		}
	}
	ready := slices.DeleteFunc(slices.Clone(s.jobs), func(o *Job) bool { return o.State != Ready })
	slices.SortStableFunc(ready, func(a, b *Job) int { return a.Finished.Compare(b.Finished) })
	var out []*Job
	for _, o := range ready {
		if need <= limit {
			break
		}
		for _, n := range o.Files {
			need -= n
		}
		out = append(out, o)
	}
	if need > limit {
		return ErrRoom
	}
	for _, o := range out {
		logging.Notice("VIDEO", "Job", o.Key, "is deleted early to make room")
		s.finish(o, Expired, "")
	}
	return nil
}

// Piece is one piece of an upload.
type Piece struct {
	Key, Code, Version string
	At, Length         int64  // where it goes, how long it is
	Size               int64  // of the whole file
	Sum                string // SHA-256 of the whole file
	BodySum            string // and of this piece
}

// Put stores a piece from body and returns how much of the file has arrived. A piece has to follow what is there; one at 0 starts the
// file again. The last one completes the file: it is checked as a whole and taken over, or thrown away (ErrFile). One piece at a time.
func (s *Store) Put(p Piece, body io.Reader) (have int64, err error) {
	cfg := s.Settings()
	switch {
	case !slices.Contains(Versions, p.Version):
		return 0, ErrVersion
	case p.Size <= 0 || p.Size > cfg.FileBytes || p.Length <= 0 || p.Length > PieceMax || p.At < 0 || p.At+p.Length > p.Size:
		return 0, ErrTooBig
	case !hashForm.MatchString(p.Sum):
		return 0, ErrFile
	}
	s.mu.Lock()
	j := s.leased(p.Key)
	if j == nil || j.Code != p.Code {
		s.mu.Unlock()
		return 0, ErrLease
	}
	if s.uploading {
		s.mu.Unlock()
		return 0, ErrBusy
	}
	path := s.file(j, p.Version)
	part, began := j.Parts[p.Version]
	if p.At == 0 {
		delete(j.Parts, p.Version)
		old, had := j.Files[p.Version] // its entry in Sums stays: it counts only together with Files
		delete(j.Files, p.Version)
		if err := s.room(p.Size, cfg.MaxBytes); err != nil {
			if had {
				j.Files[p.Version] = old
			}
			if began {
				j.Parts[p.Version] = part
			}
			s.mu.Unlock()
			return part.Have, err
		}
		if had {
			_ = os.Remove(path)
		}
		part = Part{Size: p.Size, Sum: p.Sum}
		if j.Parts == nil {
			j.Parts = map[string]Part{}
		}
		j.Parts[p.Version] = part
	} else if !began || p.At != part.Have || p.Size != part.Size || p.Sum != part.Sum {
		s.mu.Unlock()
		return part.Have, ErrOffset
	}
	err = os.MkdirAll(s.Dir, 0o700)
	if err == nil {
		if free, ferr := s.Free(s.Dir); ferr != nil || free-(part.Size-part.Have) < freeMin {
			logging.Error("VIDEO", "An upload was refused: the disk is too full")
			err = ErrRoom
		}
	}
	if err == nil {
		err = s.save()
	}
	if err != nil {
		s.mu.Unlock()
		return part.Have, err
	}
	s.uploading = true
	s.mu.Unlock()

	err = writePiece(path+".part", p, body) // the lock is free meanwhile: the piece comes over the network
	complete := err == nil && p.At+p.Length == p.Size
	if complete {
		err = checkFile(path+".part", p.Size, p.Sum)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.uploading = false
	j = s.leased(p.Key)
	if j == nil || j.Code != p.Code {
		_ = os.Remove(path + ".part")
		return 0, ErrLease
	}
	if err != nil {
		if complete { // not the announced file: nothing of it is kept
			_ = os.Remove(path + ".part")
			delete(j.Parts, p.Version)
			_ = s.save()
			return 0, err
		}
		return part.Have, err
	}
	part.Have = p.At + p.Length
	j.Parts[p.Version] = part
	j.LeaseEnd = s.Now().UTC().Add(cfg.Lease)
	if complete {
		if err := os.Rename(path+".part", path); err != nil {
			return 0, err
		}
		delete(j.Parts, p.Version)
		if j.Files == nil {
			j.Files = map[string]int64{}
		}
		j.Files[p.Version] = p.Size
		if j.Sums == nil {
			j.Sums = map[string]string{}
		}
		j.Sums[p.Version] = p.Sum
	}
	return part.Have, s.save()
}

// writePiece puts the body at its place, over anything an earlier try left there. The body has to be the announced one.
func writePiece(path string, p Piece, body io.Reader) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Truncate(p.At); err != nil {
		return err
	}
	if _, err := f.Seek(p.At, io.SeekStart); err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.CopyBuffer(io.MultiWriter(f, h), io.LimitReader(body, p.Length+1), make([]byte, 64<<10))
	if err != nil || n != p.Length || hex.EncodeToString(h.Sum(nil)) != p.BodySum {
		_ = f.Truncate(p.At)
		return ErrPiece
	}
	return f.Close()
}

// checkFile: the whole file is the announced one and an MP4.
func checkFile(path string, size int64, sum string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.CopyBuffer(struct{ io.Writer }{h}, struct{ io.Reader }{f}, make([]byte, 64<<10))
	if err != nil || n != size || hex.EncodeToString(h.Sum(nil)) != sum || checkMP4(f, size) != nil {
		return ErrFile
	}
	return nil
}

// List writes the queue for the operator, one line per job, oldest first: the job, state, record file, battle, the versions that are
// still missing and the age. Only the open jobs unless all is set. It reads the file only, so it can run while the server does. No link,
// no player.
func List(dir string, all bool, now time.Time, out io.Writer) error {
	b, err := os.ReadFile(filepath.Join(dir, queueName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	var jobs []Job
	if err := json.Unmarshal(b, &jobs); err != nil {
		return err
	}
	for _, j := range jobs {
		if !all && !j.open() {
			continue
		}
		missing := slices.DeleteFunc(slices.Clone(Versions), func(v string) bool { _, ok := j.Files[v]; return ok })
		if !j.open() || len(missing) == 0 {
			missing = []string{"-"}
		}
		if _, err := fmt.Fprintf(out, "%s %s %s battle=%d missing=%s age=%s attempts=%d\n", plain(j.Key), plain(j.State), plain(j.Record), j.Battle, strings.Join(missing, ","),
			now.Sub(j.Created).Round(time.Minute), j.Attempts); err != nil {
			return err
		}
	}
	return nil
}

// plain keeps a value from the file on its line.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if r <= ' ' || r > '~' {
			return '?'
		}
		return r
	}, s)
}
