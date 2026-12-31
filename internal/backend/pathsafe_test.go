package backend

import (
	"path/filepath"
	"testing"
)

func TestContainedJoin_OK(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	cases := []struct {
		name string
		root string
		rel  string
		want string
	}{
		{name: "nested", root: root, rel: "a/b/c", want: filepath.Join(root, "a", "b", "c")},
		{name: "dot", root: root, rel: ".", want: root},
		{name: "dot slash", root: root, rel: "./", want: root},
		{name: "internal cleanable traversal", root: root, rel: "a/../b", want: filepath.Join(root, "b")},
		{name: "trailing root slash", root: root + string(filepath.Separator), rel: "a/b", want: filepath.Join(root, "a", "b")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := containedJoin(tc.root, tc.rel)
			if err != nil {
				t.Fatalf("containedJoin(%q, %q) error = %v, want nil", tc.root, tc.rel, err)
			}
			if got != tc.want {
				t.Errorf("containedJoin(%q, %q) = %q, want %q", tc.root, tc.rel, got, tc.want)
			}
		})
	}
}

func TestContainedJoin_Rejects(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	tests := []struct {
		name string
		root string
		rel  string
	}{
		{name: "empty root", root: "", rel: "a/b"},
		{name: "empty rel", root: root, rel: ""},
		{name: "absolute", root: root, rel: "/etc/passwd"},
		{name: "parent", root: root, rel: ".."},
		{name: "leading parent", root: root, rel: "../escape"},
		{name: "embedded traversal", root: root, rel: "a/../../b"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if _, err := containedJoin(tc.root, tc.rel); err == nil {
				t.Errorf("containedJoin(%q, %q) error = nil, want rejection", tc.root, tc.rel)
			}
		})
	}
}
