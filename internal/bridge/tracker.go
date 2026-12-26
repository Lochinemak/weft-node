package bridge

import (
	"strconv"
	"sync"

	"github.com/congwa/weft/transport"
)

type TrafficTracker struct {
	mu   sync.Mutex
	last map[int][2]uint64
}

func NewTrafficTracker() *TrafficTracker {
	return &TrafficTracker{last: make(map[int][2]uint64)}
}

// Compute returns per-user [up, down] deltas and a snapshot to pass to Commit on push success.
func (t *TrafficTracker) Compute(stats []transport.UserStats) (deltas map[int][2]uint64, snap map[int][2]uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	deltas = make(map[int][2]uint64)
	snap = make(map[int][2]uint64, len(stats))
	for _, st := range stats {
		uid, err := strconv.Atoi(st.Name)
		if err != nil || uid <= 0 {
			continue
		}
		prev := t.last[uid]
		var du, dd uint64
		if st.Up >= prev[0] {
			du = st.Up - prev[0]
		} else {
			du = st.Up
		}
		if st.Down >= prev[1] {
			dd = st.Down - prev[1]
		} else {
			dd = st.Down
		}
		snap[uid] = [2]uint64{st.Up, st.Down}
		if du > 0 || dd > 0 {
			deltas[uid] = [2]uint64{du, dd}
		}
	}
	return deltas, snap
}

func (t *TrafficTracker) Commit(snap map[int][2]uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for uid, pair := range snap {
		t.last[uid] = pair
	}
}

func (t *TrafficTracker) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	clear(t.last)
}
