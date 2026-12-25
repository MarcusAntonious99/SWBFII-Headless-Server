// Package rotation holds the map rotation. The management service owns the
// order and tells the game only which map comes next, so edits never disturb
// the match in progress.
package rotation

import (
	"errors"
	"slices"
)

type Entry struct {
	ID  int    `json:"id"`
	Map string `json:"map"`
	// Removing marks a deleted entry that is still being played. It leaves
	// the list when the match ends.
	Removing bool `json:"removing,omitempty"`
}

type State struct {
	Entries []Entry `json:"entries"`
	Loop    bool    `json:"loop"`
	// Current is the entry being played, or the last one played while a
	// one-off map is on. 0 means the rotation has not started.
	Current int `json:"current"`
	// Playing is the map code the game last reported. Empty when stopped.
	Playing string `json:"playing"`
	// NextID or NextMap overrides the order once. NextMap is a one-off that
	// need not be in the list.
	NextID  int    `json:"next_id,omitempty"`
	NextMap string `json:"next_map,omitempty"`
	LastID  int    `json:"last_id"`
}

var (
	ErrNotFound = errors.New("no such rotation entry")
	ErrLast     = errors.New("the rotation needs at least one map; add another before removing this one")
	ErrOrder    = errors.New("the new order must list every rotation entry exactly once")
)

func (s *State) index(id int) int {
	return slices.IndexFunc(s.Entries, func(e Entry) bool { return e.ID == id })
}

// Active returns the entries that will be played again.
func (s *State) Active() []Entry {
	out := []Entry{}
	for _, e := range s.Entries {
		if !e.Removing {
			out = append(out, e)
		}
	}
	return out
}

// Add inserts a map so that it becomes the index-th active entry. A negative
// or too large index appends.
func (s *State) Add(code string, index int) Entry {
	s.LastID++
	e := Entry{ID: s.LastID, Map: code}
	s.Entries = slices.Insert(s.Entries, s.rawIndex(index), e)
	return e
}

func (s *State) rawIndex(index int) int {
	if index >= 0 {
		n := 0
		for i, e := range s.Entries {
			if e.Removing {
				continue
			}
			if n == index {
				return i
			}
			n++
		}
	}
	return len(s.Entries)
}

func (s *State) Remove(id int) error {
	i := s.index(id)
	if i < 0 || s.Entries[i].Removing {
		return ErrNotFound
	}
	if len(s.Active()) == 1 {
		return ErrLast
	}
	if s.NextID == id {
		s.NextID = 0
	}
	// The current entry stays as a marker, so the order continues after it.
	if s.Current == id && s.Playing != "" {
		s.Entries[i].Removing = true
	} else {
		s.dropAt(i)
	}
	return nil
}

func (s *State) dropAt(i int) {
	if s.Entries[i].ID == s.Current {
		s.Current = 0
	}
	s.Entries = slices.Delete(s.Entries, i, i+1)
}

func (s *State) Move(id, index int) error {
	i := s.index(id)
	if i < 0 || s.Entries[i].Removing {
		return ErrNotFound
	}
	e := s.Entries[i]
	s.Entries = slices.Delete(s.Entries, i, i+1)
	s.Entries = slices.Insert(s.Entries, s.rawIndex(index), e)
	return nil
}

func (s *State) SetNext(id int) error {
	i := s.index(id)
	if i < 0 || s.Entries[i].Removing {
		return ErrNotFound
	}
	s.NextID, s.NextMap = id, ""
	return nil
}

func (s *State) SetNextMap(code string) { s.NextID, s.NextMap = 0, code }
func (s *State) ClearNext()             { s.NextID, s.NextMap = 0, "" }

// Next returns the map to play after the current one. The id is 0 for a
// one-off. With loop off, the last map repeats once the end is reached.
func (s *State) Next() (id int, code string) {
	if s.NextMap != "" {
		return 0, s.NextMap
	}
	if i := s.index(s.NextID); i >= 0 {
		return s.NextID, s.Entries[i].Map
	}
	active := s.Active()
	if len(active) == 0 {
		return 0, ""
	}
	for _, e := range s.Entries[s.index(s.Current)+1:] {
		if !e.Removing {
			return e.ID, e.Map
		}
	}
	e := active[0]
	if !s.Loop {
		e = active[len(active)-1]
	}
	return e.ID, e.Map
}

// Begin returns the map to start the server with. After a crash the map that
// was running is played again; otherwise the rotation starts at the top. An
// explicitly chosen next map wins in both cases.
func (s *State) Begin(resume bool) string {
	s.Playing = ""
	s.purge()
	if i := s.index(s.Current); resume && s.NextID == 0 && s.NextMap == "" && i >= 0 {
		s.NextID = s.Current
	}
	if !resume {
		s.Current = 0
	}
	_, code := s.Next()
	return code
}

// Started records that the game has loaded a map.
func (s *State) Started(code string) {
	id, next := s.Next()
	switch {
	case code == next && id == 0: // a one-off: continue after Current later
		s.ClearNext()
	case code == next:
		s.Current = id
		s.ClearNext()
	default:
		// The game went elsewhere, e.g. someone used the in-game console.
		// Follow it if the map is in the list, nearest after Current first.
		at := s.index(s.Current) + 1
		for i := range s.Entries {
			if e := s.Entries[(at+i)%len(s.Entries)]; e.Map == code && !e.Removing {
				s.Current = e.ID
				break
			}
		}
	}
	s.Playing = code
	s.purge()
}

func (s *State) Stopped() { s.Playing = ""; s.purge() }

// purge drops deleted entries, except one that still marks the position.
func (s *State) purge() {
	for i := len(s.Entries) - 1; i >= 0; i-- {
		if s.Entries[i].Removing && (s.Entries[i].ID != s.Current || s.Playing == "") {
			s.dropAt(i)
		}
	}
}

// Replace swaps in a whole new list, e.g. from a preset. If the map being
// played is in the new list, the order continues from there.
func (s *State) Replace(codes []string, loop bool) {
	s.Entries, s.Current, s.Loop = nil, 0, loop
	s.ClearNext()
	for _, c := range codes {
		e := s.Add(c, -1)
		if s.Current == 0 && s.Playing == c {
			s.Current = e.ID
		}
	}
}
