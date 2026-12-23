package app

import "testing"

func TestTypeToSearchIsOfferedOnlyForLongMenus(t *testing.T) {
	if filterable(4) {
		t.Fatal("a four-row menu does not need searching")
	}
	if !filterable(filterThreshold) {
		t.Fatalf("a %d-row menu should offer type-to-search", filterThreshold)
	}
}
