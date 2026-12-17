package dock_test

import (
	"slices"
	"testing"

	"github.com/tsic404/kosd/api"
	"github.com/tsic404/kosd/pkg/extension"
	"github.com/tsic404/kosd/pkg/write"

	"github.com/tsic404/kos-dashboard/pkg/dock"
)

// TestDeclaration__NamesTheApplicationClassOnTheReferencePath pins the
// declarative reference to its two halves: the field path a desktop entry
// carries and the kernel class it points at. A path without the class is the
// form the framework refuses from 1.1 on (KOSD-C-98).
func TestDeclaration__NamesTheApplicationClassOnTheReferencePath(t *testing.T) {
	declaration := dock.Declaration()
	if len(declaration.Contributions.ObjectClasses) != 1 {
		t.Fatalf("declared object classes = %+v, want the desktop entry class", declaration.Contributions.ObjectClasses)
	}
	class := declaration.Contributions.ObjectClasses[0]
	want := extension.Reference{
		Path: dock.ApplicationRefPath, Group: api.Group, Kind: dock.ApplicationKind,
		MatchTargetUID: true,
	}
	if !slices.Equal(class.References, []extension.Reference{want}) {
		t.Fatalf("entry class references = %+v, want %+v", class.References, want)
	}
	if class.Group != dock.APIGroup || class.Kind != dock.EntryKind || !class.Namespaced {
		t.Fatalf("entry class = %+v, want %s/%s namespaced", class, dock.APIGroup, dock.EntryKind)
	}
}

// TestDeclaration__TargetsAFrameworkVersionTheKernelServes ties the declared
// range to the version the install path judges it against: the object-form
// reference with UID matching and the shared-class delete request are served
// from 1.3, and a later major version is outside the target (KOSD-C-16).
func TestDeclaration__TargetsAFrameworkVersionTheKernelServes(t *testing.T) {
	declaration := dock.Declaration()
	if declaration.FrameworkVersion == "" {
		t.Fatal("the declaration names no framework version range")
	}
	constraint, err := extension.ParseConstraint(declaration.FrameworkVersion)
	if err != nil {
		t.Fatalf("parse the declared range %q: %v", declaration.FrameworkVersion, err)
	}
	if !constraint.Allows(extension.FrameworkVersionSharedClassDelete) {
		t.Fatalf("range %q does not admit the kernel version %s", declaration.FrameworkVersion, extension.FrameworkVersionSharedClassDelete)
	}
	if !constraint.Allows("1.3") {
		t.Fatalf("range %q does not admit framework API 1.3", declaration.FrameworkVersion)
	}
	if constraint.Allows("1.2") {
		t.Fatalf("range %q admits 1.2, want a 1.3 floor for shared-class delete and UID matching", declaration.FrameworkVersion)
	}
	if constraint.Allows("2.0") {
		t.Fatalf("range %q admits 2.0, want a 1.x target", declaration.FrameworkVersion)
	}
}

// TestDeclaration__GrantsEntryWritesOnlyToTheClassWriter pins the class-level
// grant to C-59's default. A class writer set covers a whole role, and the
// platform's grant cannot narrow it to "only your own entry", so admitting
// another role would let every account of that role write every entry
// (DASH-C-82, KOSD-C-59).
func TestDeclaration__GrantsEntryWritesOnlyToTheClassWriter(t *testing.T) {
	var writers []write.Role
	for _, permission := range dock.Declaration().Permissions {
		if permission.Contribution == dock.EntryKind {
			writers = permission.ObjectWriters
		}
	}
	if !slices.Equal(writers, []write.Role{write.RoleOwner}) {
		t.Fatalf("entry writers = %v, want the global Owner alone", writers)
	}
}

// TestDeclaration__InjectsTheDigestPinnedControllerImage pins the runtime
// declaration the installation launches: the release build supplies the
// digest-pinned image, and the controller contribution carries it as
// runtime.image (KOSD-C-106).
func TestDeclaration__InjectsTheDigestPinnedControllerImage(t *testing.T) {
	image := "registry.example.test/kos-dashboard-controller@sha256:" +
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	previous := dock.ControllerImage
	dock.ControllerImage = image
	t.Cleanup(func() { dock.ControllerImage = previous })

	controllers := dock.Declaration().Contributions.Controllers
	if len(controllers) != 1 {
		t.Fatalf("declared controllers = %+v, want the entry lifecycle controller", controllers)
	}
	if controllers[0].Runtime == nil || controllers[0].Runtime.Image != image {
		t.Fatalf("controller runtime = %+v, want image %s", controllers[0].Runtime, image)
	}
	wantDelete := []extension.SharedClassDelete{{
		Group: dock.APIGroup, Resource: dock.EntryResource,
	}}
	if !slices.Equal(controllers[0].Runtime.SharedClassDelete, wantDelete) {
		t.Fatalf("controller shared-class delete request = %+v, want %+v",
			controllers[0].Runtime.SharedClassDelete, wantDelete)
	}
}

// TestDeclaration__OmitsTheRuntimeWithoutAnInjectedImage pins the missing
// form: without an image the declaration names no runtime, so the control
// plane reports ControllerRuntimeMissing instead of starting an unapproved
// image (KOSD-C-106, KOSD-C-110).
func TestDeclaration__OmitsTheRuntimeWithoutAnInjectedImage(t *testing.T) {
	previous := dock.ControllerImage
	dock.ControllerImage = ""
	t.Cleanup(func() { dock.ControllerImage = previous })

	controllers := dock.Declaration().Contributions.Controllers
	if len(controllers) != 1 {
		t.Fatalf("declared controllers = %+v, want the entry lifecycle controller", controllers)
	}
	if controllers[0].Runtime != nil {
		t.Fatalf("controller runtime = %+v, want the omitted declaration", controllers[0].Runtime)
	}
}

// TestDeclaration__ObservesApplicationChangesForEntryCleanup pins the
// observation set that triggers the controller when an application changes:
// an uninstall reaches its entries without waiting for an entry change
// (KOSD-C-78, KOSD-C-79, DASH-C-30).
func TestDeclaration__ObservesApplicationChangesForEntryCleanup(t *testing.T) {
	controllers := dock.Declaration().Contributions.Controllers
	if len(controllers) != 1 {
		t.Fatalf("declared controllers = %+v, want the entry lifecycle controller", controllers)
	}
	want := []extension.GroupKind{{Group: api.Group, Kind: dock.ApplicationKind}}
	if !slices.Equal(controllers[0].Observes, want) {
		t.Fatalf("controller observes = %+v, want %+v", controllers[0].Observes, want)
	}
}

// TestDeclaration__ReadsItsOwnEntriesAndApplications pins the read scope the
// KOSD-C-128 inventory needs: its own entry class across the approved
// namespaces plus the applications entries reference, while its write scope
// stays this package's API group (KOSD-C-107, KOSD-C-118).
func TestDeclaration__ReadsItsOwnEntriesAndApplications(t *testing.T) {
	declaration := dock.Declaration()
	controllers := declaration.Contributions.Controllers
	if len(controllers) != 1 {
		t.Fatalf("declared controllers = %+v, want the entry lifecycle controller", controllers)
	}
	if want := []string{dock.APIGroup}; !slices.Equal(controllers[0].Scope.Groups, want) {
		t.Fatalf("controller write groups = %v, want %v", controllers[0].Scope.Groups, want)
	}
	var readScope extension.ReadScope
	for _, permission := range declaration.Permissions {
		if permission.Contribution == dock.EntryControllerID {
			readScope = permission.ReadScope
		}
	}
	want := []extension.GroupKind{
		{Group: api.Group, Kind: dock.ApplicationKind},
		{Group: dock.APIGroup, Kind: dock.EntryKind},
	}
	if !slices.Equal(readScope.Kinds, want) {
		t.Fatalf("controller read kinds = %+v, want %+v", readScope.Kinds, want)
	}
	if len(readScope.Namespaces) != 0 {
		t.Fatalf("controller read namespaces = %v, want the approved namespace set", readScope.Namespaces)
	}
}
