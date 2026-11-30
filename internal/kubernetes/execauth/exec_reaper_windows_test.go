//go:build windows

// exec_reaper_windows_test.go — coverage
// for the Windows reaper's pure subtree walker, collectSubtree. This file is gated
// by the GOOS=windows cross-compile (it cannot RUN on the darwin/linux dev host),
// matching the Windows tree-kill's day-1 compile-gate enforcement. It unit-tests the
// visited-map cycle guard via a SYNTHETIC pid→children adjacency
// map — no live process table needed, so the otherwise OS-bound logic is verifiable.
package execauth

import (
	"reflect"
	"sort"
	"testing"
)

// collect drives collectSubtree from root over a synthetic adjacency map and
// returns the visited order.
func collect(root uint32, children map[uint32][]uint32) []uint32 {
	var out []uint32
	collectSubtree(root, children, &out, map[uint32]bool{})
	return out
}

// TestCollectSubtree_Tree walks an ordinary acyclic tree: root→{2,3}, 2→{4}.
func TestCollectSubtree_Tree(t *testing.T) {
	children := map[uint32][]uint32{
		1: {2, 3},
		2: {4},
	}
	got := collect(1, children)
	want := []uint32{1, 2, 4, 3} // DFS pre-order
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("collectSubtree order = %v, want %v", got, want)
	}
}

// TestCollectSubtree_CycleGuard pins the cycle guard: a ppid cycle (A→B→A, possible
// from PID reuse in a stale toolhelp snapshot) MUST terminate — without the visited
// map this recurses until the stack overflows and crashes Scout. Each pid is
// collected at most once.
func TestCollectSubtree_CycleGuard(t *testing.T) {
	children := map[uint32][]uint32{
		1: {2},
		2: {1}, // back-edge → cycle
	}
	got := collect(1, children)

	sorted := append([]uint32(nil), got...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	if !reflect.DeepEqual(sorted, []uint32{1, 2}) {
		t.Fatalf("cycle walk must visit each pid exactly once, got %v", got)
	}
	if len(got) != 2 {
		t.Fatalf("cycle guard must bound the walk to 2 nodes, got %d (%v)", len(got), got)
	}
}

// TestCollectSubtree_SelfParent guards the degenerate self-parent edge (A→A), the
// extreme PID-reuse case — must collect A once and stop, not infinite-loop.
func TestCollectSubtree_SelfParent(t *testing.T) {
	children := map[uint32][]uint32{42: {42}}
	got := collect(42, children)
	if !reflect.DeepEqual(got, []uint32{42}) {
		t.Fatalf("self-parent must be collected exactly once, got %v", got)
	}
}

// TestCollectSubtree_DiamondNoDoubleVisit: a diamond (1→{2,3}, 2→4, 3→4) must
// collect the shared descendant 4 only once (idempotent visited set).
func TestCollectSubtree_DiamondNoDoubleVisit(t *testing.T) {
	children := map[uint32][]uint32{
		1: {2, 3},
		2: {4},
		3: {4},
	}
	got := collect(1, children)
	seen := map[uint32]int{}
	for _, p := range got {
		seen[p]++
	}
	if seen[4] != 1 {
		t.Fatalf("shared descendant 4 must be visited once, got %d times (%v)", seen[4], got)
	}
}
