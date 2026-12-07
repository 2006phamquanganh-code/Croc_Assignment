package stream

import "time"

// reorderBuffer waits at most maxWait for a gap. It never waits indefinitely
// for loss and retains at most 128 authenticated packets (~144 KiB).
type reorderBuffer struct {
	next     uint64
	pending  map[uint64][]byte
	gapSince time.Time
	maxWait  time.Duration
}

func newReorderBuffer(next uint64) *reorderBuffer {
	return newReorderBufferWithTimeout(next, 60*time.Millisecond)
}

func newReorderBufferWithTimeout(next uint64, maxWait time.Duration) *reorderBuffer {
	if maxWait <= 0 {
		maxWait = 60 * time.Millisecond
	}
	return &reorderBuffer{next: next, pending: make(map[uint64][]byte), maxWait: maxWait}
}

func (r *reorderBuffer) push(seq uint64, body []byte, now time.Time) [][]byte {
	if seq < r.next {
		return nil
	}
	if seq-r.next >= 128 {
		r.pending = make(map[uint64][]byte)
		r.next = seq
		r.gapSince = time.Time{}
	}
	r.pending[seq] = body
	return r.flush(now)
}

func (r *reorderBuffer) flush(now time.Time) [][]byte {
	var out [][]byte
	for len(r.pending) > 0 {
		if body, ok := r.pending[r.next]; ok {
			out = append(out, body)
			delete(r.pending, r.next)
			r.next++
			r.gapSince = time.Time{}
			continue
		}
		if r.gapSince.IsZero() {
			r.gapSince = now
			break
		}
		if now.Sub(r.gapSince) < r.maxWait {
			break
		}
		lowest := uint64(maxPackets + 1)
		for seq := range r.pending {
			if seq < lowest {
				lowest = seq
			}
		}
		r.next = lowest
		r.gapSince = time.Time{}
	}
	return out
}
