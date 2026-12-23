// Package trackstore keeps each user's liked-songs library in memory and on
// disk. Memory serves requests; disk only refills memory after a restart.
//
//	read:  memory -> disk -> (caller fetches from Spotify)
//	write: memory + disk
//
// ponytail: one JSON file per user, whole file read/written. Move to SQLite when
// per-track metadata (Phase 4 BlurHash) or many users need queries.
package trackstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jendahorak/bangerid/internal/spotify"
)

// CurrentSchema is the version of the stored track fields. Raise it when
// spotify.Track gets a new field that must be fetched: an older stored library
// is then fetched again (in the background, after the stored grid is shown).
//
//	1: Unplayable and Restriction (is_playable from the API)
//	2: DurationMs (the playlist preview starts at 30%)
//	3: Cover (300 px, for small playlists)
const CurrentSchema = 3

// PlaylistKey is the store key of one playlist of one user. Liked songs use
// the plain user ID. Both parts come from Spotify; Get and Put check the characters.
func PlaylistKey(userID, playlistID string) string {
	return userID + "_pl_" + playlistID
}

// MaxAge is how long a stored library is trusted. The cheap version check
// (total, newest added_at) does not see availability changes, so a library
// older than this is fetched again in the background.
const MaxAge = 24 * time.Hour

// Library is one user's liked songs. Treat it as immutable after Put: readers
// use it without a lock, so a change must be a new Library.
type Library struct {
	UserID    string // store key: the user ID, or PlaylistKey for a playlist
	Schema    int
	Version   spotify.Version
	FetchedAt time.Time
	Tracks    []spotify.Track

	// Track ID -> index in Tracks. Built once on first use; not stored in the JSON file.
	indexOnce sync.Once
	index     map[string]int
}

// NeedsRefresh reports whether the library must be fetched again even though
// its version did not change: an older schema, or older than MaxAge.
func (l *Library) NeedsRefresh(now time.Time) bool {
	return l.Schema < CurrentSchema || now.Sub(l.FetchedAt) > MaxAge
}

// Track returns the track with this ID. O(1) after the first call.
func (l *Library) Track(trackID string) (spotify.Track, bool) {
	l.indexOnce.Do(func() {
		l.index = make(map[string]int, len(l.Tracks))
		for i, t := range l.Tracks {
			l.index[t.ID] = i
		}
	})
	i, ok := l.index[trackID]
	if !ok {
		return spotify.Track{}, false
	}
	return l.Tracks[i], true
}

type Store struct {
	dir string
	mu  sync.RWMutex
	mem map[string]*Library
}

func New(dir string) *Store {
	return &Store{dir: dir, mem: make(map[string]*Library)}
}

// validUserID allows only characters that are safe in a file name.
// The ID comes from Spotify, but it becomes a path: check it anyway.
func validUserID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, c := range id {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.'
		if !ok {
			return false
		}
	}
	return id != "." && id != ".."
}

func (s *Store) path(userID string) string {
	return filepath.Join(s.dir, "tracks_"+userID+".json")
}

// Get returns the user's library, or nil if none is stored.
func (s *Store) Get(userID string) (*Library, error) {
	if !validUserID(userID) {
		return nil, fmt.Errorf("invalid user id %q", userID)
	}

	s.mu.RLock()
	lib := s.mem[userID]
	s.mu.RUnlock()
	if lib != nil {
		return lib, nil
	}

	data, err := os.ReadFile(s.path(userID))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read library: %w", err)
	}
	lib = &Library{}
	if err := json.Unmarshal(data, lib); err != nil {
		return nil, fmt.Errorf("decode library: %w", err)
	}

	s.mu.Lock()
	s.mem[userID] = lib
	s.mu.Unlock()
	return lib, nil
}

// Put stores the library in memory and on disk.
func (s *Store) Put(lib *Library) error {
	if !validUserID(lib.UserID) {
		return fmt.Errorf("invalid user id %q", lib.UserID)
	}

	s.mu.Lock()
	s.mem[lib.UserID] = lib
	s.mu.Unlock()

	data, err := json.Marshal(lib)
	if err != nil {
		return fmt.Errorf("encode library: %w", err)
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}

	// Atomic write: a crash during WriteFile leaves only a broken .tmp file.
	// Rename replaces the old file in one step, so readers see the old or the
	// new file, never half of one.
	tmp := s.path(lib.UserID) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write library: %w", err)
	}
	if err := os.Rename(tmp, s.path(lib.UserID)); err != nil {
		return fmt.Errorf("replace library: %w", err)
	}
	return nil
}
