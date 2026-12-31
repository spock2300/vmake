package repo

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOwnerRefFromSourceKeyPreservesDoubleUnderscoreNames(t *testing.T) {
	memberKey := CanonicalSourceKey("myrepo/my__mod/sub/pkg")
	rootMemberKey := NativeMemberSourceKey("myrepo/my__mod")
	cases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"official/zlib", "official/zlib", true},
		{"myrepo/my__pkg", "myrepo/my__pkg", true},
		{"myrepo/my__mod/sub/pkg", "myrepo/my__mod", true},
		{memberKey, "myrepo/my__mod", true},
		{rootMemberKey, "myrepo/my__mod", true},
		{"//local/pkg", "", false},
		{CanonicalSourceKey("//local/pkg"), "", false},
		{"invalid", "", false},
	}
	for _, tc := range cases {
		got, ok := OwnerRefFromSourceKey(tc.in)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("OwnerRefFromSourceKey(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}

	depsDir := t.TempDir()
	for _, rel := range []string{
		"src/official/zlib/src",
		"src/" + memberKey + "/src",
		"src/" + CanonicalSourceKey("//") + "/src",
		"out/myrepo/out__only/0123456789abcdef",
	} {
		if err := os.MkdirAll(filepath.Join(depsDir, filepath.FromSlash(rel)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	owners, err := NewSourceStore(depsDir, "").ListRemoteOwners()
	if err != nil {
		t.Fatalf("ListRemoteOwners: %v", err)
	}
	wantOwners := []string{"myrepo/my__mod", "myrepo/out__only", "official/zlib"}
	if !slices.Equal(owners, wantOwners) {
		t.Fatalf("ListRemoteOwners = %v, want %v", owners, wantOwners)
	}
}
