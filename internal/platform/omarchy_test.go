package platform

import "testing"

func TestDetectOmarchy(t *testing.T) {
	tests := []struct {
		name   string
		os     OS
		distro string
		env    map[string]string
		dirs   map[string]bool
		want   bool
	}{
		{"os-release-id", OSArch, "omarchy", nil, nil, true},
		{"default-tree-on-stock-arch", OSArch, "arch", nil, map[string]bool{"/usr/share/omarchy/default/hypr": true}, true},
		{"omarchy-path-env", OSArch, "arch", map[string]string{"OMARCHY_PATH": "/opt/omarchy"}, map[string]bool{"/opt/omarchy/default/hypr": true}, true},
		{"omarchy-path-env-missing-tree", OSArch, "arch", map[string]string{"OMARCHY_PATH": "/opt/omarchy"}, map[string]bool{"/usr/share/omarchy/default/hypr": true}, false},
		{"plain-arch", OSArch, "arch", nil, nil, false},
		{"cachyos", OSArch, "cachyos", nil, nil, false},
		{"not-arch-family", OSDebian, "omarchy", nil, map[string]bool{"/usr/share/omarchy/default/hypr": true}, false},
		{"override-off", OSArch, "omarchy", map[string]string{"DOTF_OMARCHY": "0"}, nil, false},
		{"override-on", OSArch, "arch", map[string]string{"DOTF_OMARCHY": "true"}, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(k string) string { return tt.env[k] }
			isDir := func(p string) bool { return tt.dirs[p] }
			if got := detectOmarchy(tt.os, tt.distro, getenv, isDir); got != tt.want {
				t.Errorf("detectOmarchy(%s, %q) = %t, want %t", tt.os, tt.distro, got, tt.want)
			}
		})
	}
}
