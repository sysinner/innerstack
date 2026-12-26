// Copyright 2015 Eryx <evorui at gmail dot com>, All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package hostlet

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/sysinner/innerstack/v2/internal/pkgbuild"
	"github.com/sysinner/innerstack/v2/pkg/inapi"
)

// TestResolvePackage locks the specificity ordering of resolvePackage: a host
// always gets its native (os, arch) binary when one exists, degrading to "src"
// (any arch) and "all" (any os) only when necessary. The fake lister records
// the (os, arch) query sequence and returns canned responses keyed by "os/arch",
// so each case asserts both *which* package is selected and *which* candidates
// were consulted.
func TestResolvePackage(t *testing.T) {
	mkPkg := func(os, arch, state string) *inapi.Package {
		return &inapi.Package{
			Metadata: &inapi.PackageMetadata{Name: "odoo-ce"},
			Release: &inapi.PackageRelease{
				Version: "19.0.1",
				Os:      os,
				Arch:    arch,
			},
			File: &inapi.PackageFile{State: state},
		}
	}

	tests := []struct {
		name      string
		os        string                      // host os passed to resolvePackage
		arch      string                      // host arch passed to resolvePackage
		responses map[string][]*inapi.Package // keyed by queried "os/arch"
		queryErr  map[string]error            // keyed by queried "os/arch"
		wantSel   string                      // selected "os/arch", "" when wantErr
		wantErr   bool
		wantTried []string // exact sequence of "os/arch" queries
	}{
		{
			// Native binary present: most specific candidate wins, nothing else
			// is queried.
			name: "native_binary_preferred",
			os:   "linux",
			arch: "amd64",
			responses: map[string][]*inapi.Package{
				"linux/amd64": {mkPkg("linux", "amd64", inapi.PackageFileStateComplete)},
				"linux/src":   {mkPkg("linux", "src", inapi.PackageFileStateComplete)},
			},
			wantSel:   "linux/amd64",
			wantTried: []string{"linux/amd64"},
		},
		{
			// arm64 host, no arm64 binary: fall back to a linux/src release.
			name: "native_arch_miss_falls_back_to_src",
			os:   "linux",
			arch: "arm64",
			responses: map[string][]*inapi.Package{
				"linux/src": {mkPkg("linux", "src", inapi.PackageFileStateComplete)},
			},
			wantSel:   "linux/src",
			wantTried: []string{"linux/arm64", "linux/src"},
		},
		{
			// src-only catalog on any host.
			name: "src_only_package",
			os:   "linux",
			arch: "amd64",
			responses: map[string][]*inapi.Package{
				"linux/src": {mkPkg("linux", "src", inapi.PackageFileStateComplete)},
			},
			wantSel:   "linux/src",
			wantTried: []string{"linux/amd64", "linux/src"},
		},
		{
			// Native release still uploading: error, do NOT silently fall back
			// (that would mask a transient upload state).
			name: "incomplete_native_does_not_fall_back",
			os:   "linux",
			arch: "amd64",
			responses: map[string][]*inapi.Package{
				"linux/amd64": {mkPkg("linux", "amd64", inapi.PackageFileStateUploading)},
				"linux/src":   {mkPkg("linux", "src", inapi.PackageFileStateComplete)},
			},
			wantErr:   true,
			wantTried: []string{"linux/amd64"},
		},
		{
			// RPC failure on the native query aborts immediately.
			name:      "native_query_error_aborts",
			os:        "linux",
			arch:      "amd64",
			queryErr:  map[string]error{"linux/amd64": errors.New("rpc unavailable")},
			wantErr:   true,
			wantTried: []string{"linux/amd64"},
		},
		{
			// Nothing for any (os, arch) candidate: all four are tried.
			name:      "all_candidates_miss_returns_error",
			os:        "linux",
			arch:      "arm64",
			responses: map[string][]*inapi.Package{},
			wantErr:   true,
			wantTried: []string{"linux/arm64", "linux/src", "all/arm64", "all/src"},
		},
		{
			// No driver info -> empty native arch: the native-arch slot is
			// skipped and only the src candidates are queried.
			name: "empty_arch_skips_native_slot",
			os:   "linux",
			arch: "",
			responses: map[string][]*inapi.Package{
				"linux/src": {mkPkg("linux", "src", inapi.PackageFileStateComplete)},
			},
			wantSel:   "linux/src",
			wantTried: []string{"linux/src"},
		},
		{
			// freebsd host, no freebsd release: fall back to an all/amd64
			// release (os wildcard beats the arch wildcard in specificity).
			name: "native_os_miss_falls_back_to_all",
			os:   "freebsd",
			arch: "amd64",
			responses: map[string][]*inapi.Package{
				"all/amd64": {mkPkg("all", "amd64", inapi.PackageFileStateComplete)},
			},
			wantSel:   "all/amd64",
			wantTried: []string{"freebsd/amd64", "freebsd/src", "all/amd64"},
		},
		{
			// Universal source package: every concrete candidate misses before
			// landing on all/src.
			name: "all_src_universal_fallback",
			os:   "darwin",
			arch: "arm64",
			responses: map[string][]*inapi.Package{
				"all/src": {mkPkg("all", "src", inapi.PackageFileStateComplete)},
			},
			wantSel:   "all/src",
			wantTried: []string{"darwin/arm64", "darwin/src", "all/arm64", "all/src"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var tried []string
			lister := packageLister(
				func(ctx context.Context, req *inapi.PackageListRequest) (*inapi.PackageListResponse, error) {
					key := req.Os + "/" + req.Arch
					tried = append(tried, key)
					if tt.queryErr != nil {
						if e, ok := tt.queryErr[key]; ok {
							return nil, e
						}
					}
					return &inapi.PackageListResponse{Items: tt.responses[key]}, nil
				},
			)

			pkg, err := resolvePackage(context.Background(), lister,
				"odoo-ce", "19.0", tt.os, tt.arch)

			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got package %s/%s", pkg.Release.Os, pkg.Release.Arch)
				}
			} else {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				gotSel := pkg.Release.Os + "/" + pkg.Release.Arch
				if gotSel != tt.wantSel {
					t.Errorf("selected = %q, want %q", gotSel, tt.wantSel)
				}
			}

			if !reflect.DeepEqual(tried, tt.wantTried) {
				t.Errorf("queried candidates = %v, want %v", tried, tt.wantTried)
			}
		})
	}
}

func writeTestIPK(t *testing.T, ipkPath string) {
	t.Helper()

	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	entries := []struct {
		name     string
		typeflag byte
		mode     int64
		body     string
	}{
		{name: ".", typeflag: tar.TypeDir, mode: 0755},
		{name: "bin/", typeflag: tar.TypeDir, mode: 0755},
		{name: "bin/app", typeflag: tar.TypeReg, mode: 0755, body: "hello"},
	}
	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e.name,
			Typeflag: e.typeflag,
			Mode:     e.mode,
			Size:     int64(len(e.body)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %s: %v", e.name, err)
		}
		if e.body != "" {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatalf("write tar body %s: %v", e.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}

	header, err := json.Marshal(&inapi.Package{
		Metadata: &inapi.PackageMetadata{Name: "testapp", Version: "1.0.0"},
		Release:  &inapi.PackageRelease{Version: "1.0.0", Os: "linux", Arch: "amd64"},
	})
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}

	f, err := os.Create(ipkPath)
	if err != nil {
		t.Fatalf("create ipk: %v", err)
	}
	defer f.Close()
	if _, err := f.Write([]byte(pkgbuild.PackageMagic)); err != nil {
		t.Fatalf("write magic: %v", err)
	}
	if err := binary.Write(f, binary.LittleEndian, uint32(len(header))); err != nil {
		t.Fatalf("write header len: %v", err)
	}
	if _, err := f.Write(header); err != nil {
		t.Fatalf("write header: %v", err)
	}
	if _, err := f.Write(tarBuf.Bytes()); err != nil {
		t.Fatalf("write tar data: %v", err)
	}
}

func TestExtractPackageAtomicallyPermissions(t *testing.T) {
	base := t.TempDir()
	ipkPath := filepath.Join(base, "testapp_1.0.0_linux_amd64.ipk")
	writeTestIPK(t, ipkPath)

	installPath := filepath.Join(base, "install", "testapp_1.0.0_linux_amd64")
	if err := os.MkdirAll(filepath.Dir(installPath), 0755); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}

	if err := extractPackageAtomically(ipkPath, installPath); err != nil {
		t.Fatalf("first extractPackageAtomically() error: %v", err)
	}

	info, err := os.Stat(installPath)
	if err != nil {
		t.Fatalf("stat installPath: %v", err)
	}
	if got := info.Mode().Perm(); got != 0755 {
		t.Errorf("installPath mode = %o, want 0755", got)
	}
	gotBody, err := os.ReadFile(filepath.Join(installPath, "bin", "app"))
	if err != nil {
		t.Fatalf("read bin/app: %v", err)
	}
	if string(gotBody) != "hello" {
		t.Errorf("bin/app = %q, want %q", gotBody, "hello")
	}

	// Simulate a second concurrent publish targeting the existing install dir.
	if err := extractPackageAtomically(ipkPath, installPath); err != nil {
		t.Fatalf("second extractPackageAtomically() error: %v", err)
	}
	info, err = os.Stat(installPath)
	if err != nil {
		t.Fatalf("stat installPath after second call: %v", err)
	}
	if got := info.Mode().Perm(); got != 0755 {
		t.Errorf("installPath mode after second call = %o, want 0755", got)
	}
}

func TestEnsurePackageDirMode(t *testing.T) {
	tests := []struct {
		name     string
		setup    func(t *testing.T) string
		wantErr  bool
		wantMode os.FileMode
	}{
		{
			name: "repairs 0700 directory",
			setup: func(t *testing.T) string {
				dir := filepath.Join(t.TempDir(), "pkg-0700")
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatalf("mkdir 0700: %v", err)
				}
				return dir
			},
			wantMode: 0755,
		},
		{
			name: "keeps 0755 directory",
			setup: func(t *testing.T) string {
				dir := filepath.Join(t.TempDir(), "pkg-0755")
				if err := os.Mkdir(dir, 0755); err != nil {
					t.Fatalf("mkdir 0755: %v", err)
				}
				return dir
			},
			wantMode: 0755,
		},
		{
			name: "missing path returns error",
			setup: func(t *testing.T) string {
				return filepath.Join(t.TempDir(), "does-not-exist")
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := tt.setup(t)
			err := ensurePackageDirMode(target)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ensurePackageDirMode(%s) expected error, got nil", target)
				}
				return
			}
			if err != nil {
				t.Fatalf("ensurePackageDirMode(%s) unexpected error: %v", target, err)
			}
			info, err := os.Stat(target)
			if err != nil {
				t.Fatalf("stat %s: %v", target, err)
			}
			if got := info.Mode().Perm(); got != tt.wantMode {
				t.Errorf("mode = %o, want %o", got, tt.wantMode)
			}
		})
	}
}
