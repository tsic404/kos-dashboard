package apphost

import "testing"

func TestPackageKey__JoinsExtensionAndVersion(t *testing.T) {
	if got := packageKey("files-ext", "1.0.0"); got != "files-ext\x001.0.0" {
		t.Fatalf("packageKey = %q, want the extension and version joined", got)
	}
}

// TestNormalizeAssetPath__StaysUnderTheRoot checks the stored form of an asset
// path: a leading slash and dot segments collapse, and a traversal path cleans
// to a name under the root instead of escaping it (KOSD-C-73).
func TestNormalizeAssetPath__StaysUnderTheRoot(t *testing.T) {
	cases := map[string]string{
		"index.html": "index.html",
		"/app.css":   "app.css",
		"a/../b":     "b",
		"a//b":       "a/b",
		"a/b/":       "a/b",
		"./dot":      "dot",
		"../escape":  "escape",
		"":           "",
		".":          "",
	}
	for address, want := range cases {
		if got := normalizeAssetPath(address); got != want {
			t.Errorf("normalizeAssetPath(%q) = %q, want %q", address, got, want)
		}
	}
}

// TestSameFiles__ReportByteEquality checks the comparison a republish is judged
// by: equal bytes are the same whatever the spelling of a path, and a changed
// byte, a missing file or another file are not (KOSD-C-73).
func TestSameFiles__ReportByteEquality(t *testing.T) {
	left := map[string][]byte{"index.html": []byte("v1"), "app.css": []byte("body{}")}
	right := map[string][]byte{"app.css": []byte("body{}"), "index.html": []byte("v1")}
	if !sameFiles(left, right) {
		t.Fatal("two publishes with the same bytes are not the same")
	}
	if !sameFiles(left, map[string][]byte{"./index.html": []byte("v1"), "app.css": []byte("body{}")}) {
		t.Fatal("a differently spelled path is not the same stored file")
	}
	if sameFiles(left, map[string][]byte{"index.html": []byte("v2"), "app.css": []byte("body{}")}) {
		t.Fatal("different bytes are the same")
	}
	if sameFiles(left, map[string][]byte{"index.html": []byte("v1")}) {
		t.Fatal("a publish missing a file is the same")
	}
	if sameFiles(map[string][]byte{"a": []byte("x"), "b": []byte("y")},
		map[string][]byte{"a": []byte("x"), "c": []byte("y")}) {
		t.Fatal("a publish naming another file is the same")
	}
}
