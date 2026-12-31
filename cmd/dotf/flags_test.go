package main

import (
	"bytes"
	"flag"
	"slices"
	"strings"
	"testing"
)

func TestParseInterspersed(t *testing.T) {
	type parsed struct {
		dryRun   bool
		manifest string
		keep     int
		items    []string
		pos      []string
		visited  []string
	}

	cases := []struct {
		name      string
		args      []string
		want      parsed
		wantErr   string
		wantEmpty bool
	}{
		{
			name:      "empty",
			args:      nil,
			want:      parsed{keep: 10},
			wantEmpty: true,
		},
		{
			name:      "bare double-dash",
			args:      []string{"--"},
			want:      parsed{keep: 10},
			wantEmpty: true,
		},
		{
			name: "trailing double-dash",
			args: []string{"apply", "--"},
			want: parsed{
				keep: 10,
				pos:  []string{"apply"},
			},
		},
		{
			name: "flags only",
			args: []string{"--dry-run", "--manifest", "/tmp/m.toml", "--keep", "5"},
			want: parsed{
				dryRun:   true,
				manifest: "/tmp/m.toml",
				keep:     5,
				visited:  []string{"dry-run", "keep", "manifest"},
			},
			wantEmpty: true,
		},
		{
			name: "positionals only",
			args: []string{"alpha", "beta", "gamma"},
			want: parsed{
				keep: 10,
				pos:  []string{"alpha", "beta", "gamma"},
			},
		},
		{
			name: "flags before positional",
			args: []string{"--dry-run", "--manifest", "/tmp/m.toml", "apply"},
			want: parsed{
				dryRun:   true,
				manifest: "/tmp/m.toml",
				keep:     10,
				pos:      []string{"apply"},
				visited:  []string{"dry-run", "manifest"},
			},
		},
		{
			name: "flags after positional",
			args: []string{"apply", "--dry-run", "--keep", "3"},
			want: parsed{
				dryRun:  true,
				keep:    3,
				pos:     []string{"apply"},
				visited: []string{"dry-run", "keep"},
			},
		},
		{
			name: "interspersed bool and value flags across multiple positionals",
			args: []string{"--dry-run", "rg", "--manifest", "/tmp/m.toml", "fd", "--keep=7", "bat"},
			want: parsed{
				dryRun:   true,
				manifest: "/tmp/m.toml",
				keep:     7,
				pos:      []string{"rg", "fd", "bat"},
				visited:  []string{"dry-run", "keep", "manifest"},
			},
		},
		{
			name: "repeatable flag.Value interspersed across positionals",
			args: []string{"--item", "one", "rg", "--item=two", "fd", "--item", "three"},
			want: parsed{
				keep:    10,
				items:   []string{"one", "two", "three"},
				pos:     []string{"rg", "fd"},
				visited: []string{"item"},
			},
		},
		{
			name: "single-dash long flag after positional",
			args: []string{"status", "-dry-run"},
			want: parsed{
				dryRun:  true,
				keep:    10,
				pos:     []string{"status"},
				visited: []string{"dry-run"},
			},
		},
		{
			name: "repeated value flag last wins",
			args: []string{"--manifest", "/first", "rg", "--manifest", "/second"},
			want: parsed{
				manifest: "/second",
				keep:     10,
				pos:      []string{"rg"},
				visited:  []string{"manifest"},
			},
		},
		{
			name: "double-dash before single flag-like token treats it as positional",
			args: []string{"--", "--dry-run"},
			want: parsed{
				keep: 10,
				pos:  []string{"--dry-run"},
			},
		},
		{
			name:    "unknown flag before positional",
			args:    []string{"--bogus", "apply"},
			wantErr: "flag provided but not defined: -bogus",
		},
		{
			name:    "unknown flag after positional",
			args:    []string{"apply", "--bogus"},
			wantErr: "flag provided but not defined: -bogus",
		},
		{
			name:    "missing flag value after positional",
			args:    []string{"apply", "--manifest"},
			wantErr: "flag needs an argument: -manifest",
		},
		{
			name:    "invalid typed flag value after positional",
			args:    []string{"prune", "--keep", "notanint"},
			wantErr: `invalid value "notanint" for flag -keep`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			var stderr bytes.Buffer
			fs.SetOutput(&stderr)

			dryRun := fs.Bool("dry-run", false, "dry run")
			manifest := fs.String("manifest", "", "manifest path")
			keep := fs.Int("keep", 10, "keep count")
			var items []string
			fs.Func("item", "repeatable item", func(v string) error {
				items = append(items, v)
				return nil
			})

			inputCopy := slices.Clone(tc.args)
			pos, err := parseInterspersed(fs, tc.args)
			if !slices.Equal(tc.args, inputCopy) {
				t.Fatalf("parseInterspersed mutated input slice: got %v, want %v", tc.args, inputCopy)
			}

			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("parseInterspersed(%v) error = nil, want substring %q", tc.args, tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error = %q, want substring %q", err.Error(), tc.wantErr)
				}
				if !strings.Contains(stderr.String(), tc.wantErr) {
					t.Errorf("stderr = %q, want substring %q", stderr.String(), tc.wantErr)
				}
				if pos != nil {
					t.Errorf("positionals on error = %v, want nil", pos)
				}
				return
			}

			if err != nil {
				t.Fatalf("parseInterspersed(%v) unexpected error = %v (stderr=%q)", tc.args, err, stderr.String())
			}
			if stderr.Len() != 0 {
				t.Errorf("stderr = %q, want empty", stderr.String())
			}
			if tc.wantEmpty {
				if len(pos) != 0 {
					t.Errorf("positionals = %v, want empty", pos)
				}
			} else if !slices.Equal(pos, tc.want.pos) {
				t.Errorf("positionals = %v, want %v", pos, tc.want.pos)
			}
			if *dryRun != tc.want.dryRun {
				t.Errorf("dryRun = %v, want %v", *dryRun, tc.want.dryRun)
			}
			if *manifest != tc.want.manifest {
				t.Errorf("manifest = %q, want %q", *manifest, tc.want.manifest)
			}
			if *keep != tc.want.keep {
				t.Errorf("keep = %d, want %d", *keep, tc.want.keep)
			}
			if !slices.Equal(items, tc.want.items) {
				t.Errorf("items = %v, want %v", items, tc.want.items)
			}

			var visited []string
			fs.Visit(func(f *flag.Flag) {
				visited = append(visited, f.Name)
			})
			if !slices.Equal(visited, tc.want.visited) {
				t.Errorf("fs.Visit() = %v, want %v", visited, tc.want.visited)
			}
		})
	}
}
