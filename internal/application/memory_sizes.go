package application

import (
	"fmt"
	"maps"
	"sync"
	"time"

	"masamong/internal/memory/engine"
)

// memSizes is one count of the memory: what the doctor, the memory status, the dashboard's checklist and the
// block list show of it.
type memSizes struct {
	counts  map[string]int // store.Counts
	inSpace int            // embedded leaves in the space search reads
}

// memSizesFresh is how long a count (and the residency measurement) is reused while nothing it depends on
// changed. It outlasts the console's 30-second poll; a change nothing announces shows after it.
const memSizesFresh = 2 * time.Minute

// memSizesCache keeps the last count. A count reads every leaf row, a second or more on a small server with a
// large memory, and an open console asks every 30 seconds and at every event.
type memSizesCache struct {
	mu  sync.Mutex
	key string
	at  time.Time
	got memSizes
}

// memorySizes counts the memory, or returns the last count while nothing changed: the embedding space, the
// loaded index (leaves are cut and embedded before each load) and the stored messages. A memory without a
// searchable leaf is counted every time: it is small, or the status must leave "waiting" at once. Requests
// at the same time share one count.
func (s *Service) memorySizes(eng *engine.Engine) (memSizes, error) {
	c := &s.memSizeCache
	c.mu.Lock()
	defer c.mu.Unlock()
	gen, err := eng.Store.Generation()
	if err != nil {
		return memSizes{}, err
	}
	key := fmt.Sprintf("%s|%d|%s", eng.EmbedSpace(), eng.LoadedAt().UnixNano(), gen)
	if c.key != key || time.Since(c.at) >= memSizesFresh {
		counts, inSpace, err := eng.Store.CountsIn(eng.EmbedSpace())
		if err != nil {
			return memSizes{}, err
		}
		c.key, c.at, c.got = key, time.Now(), memSizes{counts: counts, inSpace: inSpace}
		if inSpace == 0 {
			c.key = ""
		}
	}
	return memSizes{counts: maps.Clone(c.got.counts), inSpace: c.got.inSpace}, nil
}
