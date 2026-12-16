package service

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/kyleaupton/arrflix/internal/configmanifest"
)

func TestNetChanges(t *testing.T) {
	t.Parallel()
	rule, cf := configmanifest.KindRoutingRule, configmanifest.KindCustomFormat
	snap := func(name string) configmanifest.Snapshot { return configmanifest.Snapshot{"name": name} }

	cases := []struct {
		name    string
		changes []batchChange
		want    []netChange
	}{
		{
			name:    "one update",
			changes: []batchChange{{kind: rule, id: "a", before: snap("1"), after: snap("2")}},
			want:    []netChange{{kind: rule, id: "a", name: "", before: snap("1"), after: snap("2")}},
		},
		{
			name: "first before and last after",
			changes: []batchChange{
				{kind: rule, id: "a", before: snap("1"), after: snap("2")},
				{kind: cf, id: "f", before: nil, after: snap("x")},
				{kind: rule, id: "a", before: snap("2"), after: snap("3")},
			},
			want: []netChange{
				{kind: rule, id: "a", before: snap("1"), after: snap("3")},
				{kind: cf, id: "f", before: nil, after: snap("x")},
			},
		},
		{
			name: "created and deleted within the batch",
			changes: []batchChange{
				{kind: rule, id: "a", before: nil, after: snap("1")},
				{kind: rule, id: "a", before: snap("1"), after: nil},
			},
		},
		{
			name: "left as it began",
			changes: []batchChange{
				{kind: rule, id: "a", before: snap("1"), after: snap("2")},
				{kind: rule, id: "a", before: snap("2"), after: snap("1")},
			},
		},
		{
			name: "a stored number equals a fresh one",
			changes: []batchChange{{kind: rule, id: "a",
				before: configmanifest.Snapshot{"n": int64(1)}, after: configmanifest.Snapshot{"n": float64(1)}}},
		},
		{
			name: "same id, different kinds",
			changes: []batchChange{
				{kind: rule, id: "x", before: nil, after: snap("1")},
				{kind: cf, id: "x", before: snap("1"), after: nil},
			},
			want: []netChange{
				{kind: rule, id: "x", before: nil, after: snap("1")},
				{kind: cf, id: "x", before: snap("1"), after: nil},
			},
		},
		{
			name: "changed by something else in between",
			changes: []batchChange{
				{kind: rule, id: "a", before: snap("1"), after: snap("2")},
				{kind: rule, id: "a", before: snap("other"), after: snap("3")},
			},
			want: []netChange{{kind: rule, id: "a", before: snap("1"), after: snap("3"), gap: &timeSpan{}}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := netChanges(tc.changes)
			if len(got) != len(tc.want) {
				t.Fatalf("got %d changes %+v, want %d", len(got), got, len(tc.want))
			}
			for i := range got {
				g, w := got[i], tc.want[i]
				if g.kind != w.kind || g.id != w.id || !sameJSON(g.before, w.before) || !sameJSON(g.after, w.after) || (g.gap == nil) != (w.gap == nil) {
					t.Errorf("change %d = %+v, want %+v", i, g, w)
				}
			}
		})
	}
}

func TestReplayOrder(t *testing.T) {
	t.Parallel()
	a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	ids := func(xs ...uuid.UUID) []uuid.UUID { return xs }

	cases := []struct {
		name    string
		current []uuid.UUID
		ops     []orderOp
		want    []uuid.UUID
		ok      bool
	}{
		{"undo a create", ids(a, b, c), []orderOp{{kind: orderCreate, id: c, index: 2}}, ids(a, b), true},
		{"undo a delete puts it back at its index", ids(a, c), []orderOp{{kind: orderDelete, id: b, index: 1}}, ids(a, b, c), true},
		{"undo a delete goes last when the list is shorter", ids(a), []orderOp{{kind: orderDelete, id: b, index: 2}}, ids(a, b), true},
		{"undo a reorder", ids(b, a, c), []orderOp{{kind: orderReorder, before: ids(a, b, c), after: ids(b, a, c)}}, ids(a, b, c), true},
		{"a reorder that no longer applies", ids(c, a, b), []orderOp{{kind: orderReorder, before: ids(a, b, c), after: ids(b, a, c)}}, nil, false},
		{
			name:    "newest first",
			current: ids(d, b, a),
			ops: []orderOp{
				{kind: orderDelete, id: c, index: 2},                      // a b c -> a b
				{kind: orderReorder, before: ids(a, b), after: ids(b, a)}, // -> b a
				{kind: orderCreate, id: d, index: 0},                      // -> d b a
			},
			want: ids(a, b, c),
			ok:   true,
		},
		{
			name:    "created and deleted within the batch",
			current: ids(a),
			ops:     []orderOp{{kind: orderCreate, id: b, index: 1}, {kind: orderDelete, id: b, index: 1}},
			want:    ids(a),
			ok:      true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := replayOrder(tc.current, tc.ops)
			if ok != tc.ok || (ok && !slices.Equal(got, tc.want)) {
				t.Errorf("replayOrder = %v, %v; want %v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}
