package eventqueue

import "testing"

// TestSeenSetForgetsTheOldestFirstAndNothingElse
//
// Expected output: ids within the capacity are all remembered; adding one more
// forgets only the oldest; adding a remembered id again changes nothing.
func TestSeenSetForgetsTheOldestFirstAndNothingElse(t *testing.T) {
	s := newSeenSet(3)
	for _, id := range []string{"a", "b", "c"} {
		s.add(id)
	}
	s.add("b") // already there: no eviction
	for _, id := range []string{"a", "b", "c"} {
		if !s.has(id) {
			t.Fatalf("%s forgotten too early", id)
		}
	}
	s.add("d")
	if s.has("a") {
		t.Fatal("the oldest id was kept")
	}
	for _, id := range []string{"b", "c", "d"} {
		if !s.has(id) {
			t.Fatalf("%s forgotten, only the oldest should go", id)
		}
	}
	s.add("e")
	if s.has("b") || !s.has("c") || !s.has("d") || !s.has("e") {
		t.Fatal("the second eviction did not forget exactly b")
	}
}
