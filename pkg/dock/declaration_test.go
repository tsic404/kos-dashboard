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
	want := extension.Reference{Path: dock.ApplicationRefPath, Group: api.Group, Kind: dock.ApplicationKind}
	if !slices.Equal(class.References, []extension.Reference{want}) {
		t.Fatalf("entry class references = %+v, want %+v", class.References, want)
	}
	if class.Group != dock.APIGroup || class.Kind != dock.EntryKind || !class.Namespaced {
		t.Fatalf("entry class = %+v, want %s/%s namespaced", class, dock.APIGroup, dock.EntryKind)
	}
}

// TestDeclaration__TargetsAFrameworkVersionTheKernelServes ties the declared
// range to the version the install path judges it against: the object-form
// reference the class declares is served from 1.1, and a later major version
// is outside the target (KOSD-C-16).
func TestDeclaration__TargetsAFrameworkVersionTheKernelServes(t *testing.T) {
	declaration := dock.Declaration()
	if declaration.FrameworkVersion == "" {
		t.Fatal("the declaration names no framework version range")
	}
	constraint, err := extension.ParseConstraint(declaration.FrameworkVersion)
	if err != nil {
		t.Fatalf("parse the declared range %q: %v", declaration.FrameworkVersion, err)
	}
	if !constraint.Allows(extension.FrameworkVersion) {
		t.Fatalf("range %q does not admit the kernel version %s", declaration.FrameworkVersion, extension.FrameworkVersion)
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
