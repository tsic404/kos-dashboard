package dock_test

import (
	"strings"
	"testing"

	"github.com/tsic404/kos-dashboard/pkg/dock"
)

// TestDesktopPage__ObjectReferencesNameTheProduct pins the reference form the
// shell routes on: an item reference starts with the product identifier, so a
// reference without it reaches no reader and the page answers capability
// missing (KOSD-C-22, KOSD-C-53).
func TestDesktopPage__ObjectReferencesNameTheProduct(t *testing.T) {
	for _, item := range dock.DesktopPage().Items {
		if item.Reference == "" {
			continue
		}
		if !strings.HasPrefix(item.Reference, dock.Identifier+"/") {
			t.Errorf("item %q reference = %q, want it prefixed with %q", item.ID, item.Reference, dock.Identifier+"/")
		}
	}
}
