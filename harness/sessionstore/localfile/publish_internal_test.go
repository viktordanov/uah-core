package localfile

import "testing"

// BenchmarkPublishHistory isolates writing a fork with an already replayed
// parent. Include the same sync and atomic rename as a new session.
func BenchmarkPublishHistory(b *testing.B) {
	store, err := New(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	state := testState(b, "child", 1000)
	b.ReportAllocs()
	for b.Loop() {
		if err := store.publishInitialState(state); err != nil {
			b.Fatal(err)
		}
	}
}
