package eventqueue

import "sync"

// seenSet remembers the most recent event ids so a message the broker
// redelivers (a lost acknowledgement, a reconnect) is delivered once. It is
// bounded: the oldest id is forgotten first. Redelivery of the same event
// happens within moments, long before a few thousand newer events arrive.
type seenSet struct {
	mu    sync.Mutex
	ids   map[string]struct{}
	order []string
	next  int
}

func newSeenSet(capacity int) *seenSet {
	return &seenSet{ids: make(map[string]struct{}, capacity), order: make([]string, 0, capacity)}
}

// has reports whether id was remembered.
func (s *seenSet) has(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.ids[id]

	return ok
}

// add remembers id, forgetting the oldest one when the set is full.
func (s *seenSet) add(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.ids[id]; ok {
		return
	}
	if len(s.order) < cap(s.order) {
		s.order = append(s.order, id)
	} else {
		delete(s.ids, s.order[s.next])
		s.order[s.next] = id
		s.next = (s.next + 1) % len(s.order)
	}
	s.ids[id] = struct{}{}
}
