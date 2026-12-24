package application

import (
	"fmt"
	"maps"
	"sync"
	"time"

	"masamong/internal/memory/engine"
	"masamong/internal/memory/store"
)

// keptFresh is how long a kept answer (and the residency measurement) is reused while its key stays the same.
// It outlasts the console's 30-second poll; a change the key does not see shows after it.
const keptFresh = 2 * time.Minute

// kept holds an answer that takes a pass over a large table until its key changes. Requests at the same time
// share one read.
type kept[T any] struct {
	mu  sync.Mutex
	key string
	at  time.Time // when it was read
	val T
}

// get returns the held answer, or reads a new one. read also says whether to hold it.
func (k *kept[T]) get(key string, read func() (val T, hold bool, err error)) (T, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.key == key && time.Since(k.at) < keptFresh {
		return k.val, nil
	}
	val, hold, err := read()
	if err != nil {
		return val, err
	}
	k.key, k.at, k.val = "", time.Now(), val
	if hold {
		k.key = key
	}
	return val, nil
}

// drop forgets the answer: what it says has just been changed.
func (k *kept[T]) drop() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.key = ""
}

// memSizes is one count of the memory: what the doctor, the memory status, the dashboard's checklist and the
// block list show of it.
type memSizes struct {
	counts  map[string]int // store.Counts
	inSpace int            // embedded leaves in the space search reads
}

// memorySizes counts the memory when something changed: the embedding space, the loaded index (leaves are cut
// and embedded before each load) or the stored messages. A count reads every leaf row, a second or more on a
// small server with a large memory, and an open console asks every 30 seconds and at every event. A memory
// without a searchable leaf is counted every time: it is small, or its status must leave "waiting" at once.
func (s *Service) memorySizes(eng *engine.Engine) (memSizes, error) {
	gen, err := eng.Store.Generation()
	if err != nil {
		return memSizes{}, err
	}
	space := eng.EmbedSpace()
	size, err := s.memSizes.get(fmt.Sprintf("%s|%d|%s", space, eng.LoadedAt().UnixNano(), gen), func() (memSizes, bool, error) {
		counts, inSpace, err := eng.Store.CountsIn(space)
		return memSizes{counts: counts, inSpace: inSpace}, inSpace > 0, err
	})
	size.counts = maps.Clone(size.counts)
	return size, err
}

// roomSpans is store.RoomSpans, read again when a message or a room changed. The map is shared: read only.
func (s *Service) roomSpans(eng *engine.Engine) (map[string]store.RoomSpan, error) {
	gen, err := eng.Store.Generation()
	if err != nil {
		return nil, err
	}
	return s.spans.get(gen, func() (map[string]store.RoomSpan, bool, error) {
		spans, err := eng.Store.RoomSpans()
		return spans, true, err
	})
}

// speakerCount is a name as the stored messages have it, and how much they hold of it.
type speakerCount struct {
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Rooms    int    `json:"rooms"`
	Messages int    `json:"messages"`
	Accounts int    `json:"accounts"`
}

// speakers counts the stored messages by name, the 500 most frequent names, again when a message or a room changed: the
// count reads every message, two seconds on a small server with a large memory, and the page lists again after each
// name that is linked. The list is shared: read only.
func (s *Service) speakers() []speakerCount {
	read := func() ([]speakerCount, bool, error) {
		rows, err := s.Store.Reader().Query(`SELECT actor_label, platform, COUNT(DISTINCT room), COUNT(*), COUNT(DISTINCT actor_account)
			FROM memory_observations WHERE record_kind='human_text' AND deleted_at='' GROUP BY actor_label, platform ORDER BY COUNT(*) DESC, actor_label, platform LIMIT 500`)
		if err != nil {
			return nil, false, err
		}
		defer rows.Close()
		list := []speakerCount{}
		for rows.Next() {
			var c speakerCount
			if err := rows.Scan(&c.Name, &c.Platform, &c.Rooms, &c.Messages, &c.Accounts); err != nil {
				return nil, false, err
			}
			list = append(list, c)
		}
		return list, true, rows.Err()
	}
	var list []speakerCount
	var err error
	if eng, engErr := s.MemoryEngine(); engErr != nil {
		list, _, err = read()
	} else if gen, genErr := eng.Store.Generation(); genErr != nil {
		list, _, err = read()
	} else {
		list, err = s.speakerList.get(gen, read)
	}
	if err != nil {
		s.Log.Warn("the stored names could not be counted", "err", err)
		return []speakerCount{}
	}
	return list
}
