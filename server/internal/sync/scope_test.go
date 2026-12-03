package sync

import (
	"maps"
	"slices"
	"testing"
)

// A synchronized table without a scope rule would reach every account or
// none: adding one to tables() means writing its rule (SPEC §7.1, §7.6).
func TestEverySyncedTableHasAScope(t *testing.T) {
	synced := slices.Sorted(slices.Values(tables()))
	ruled := slices.Sorted(maps.Keys(rules()))
	if !slices.Equal(synced, ruled) {
		t.Fatalf("synced tables %v, scope rules %v", synced, ruled)
	}
	for table, r := range rules() {
		if r.of == nil || r.sees == "" {
			t.Errorf("%s: incomplete rule %+v", table, r)
		}
	}
}
