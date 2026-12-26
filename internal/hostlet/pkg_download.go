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
	"context"
	"fmt"
	"hash/crc32"
	"log/slog"
	"os"
	"path"
	"runtime"
	"strings"
	"time"

	"github.com/sysinner/innerstack/v2/internal/client"
	"github.com/sysinner/innerstack/v2/internal/config"
	"github.com/sysinner/innerstack/v2/internal/hostlet/hostapi"
	"github.com/sysinner/innerstack/v2/internal/hostlet/hoststatus"
	"github.com/sysinner/innerstack/v2/internal/pkgbuild"
	"github.com/sysinner/innerstack/v2/pkg/inapi"
)

// PackagePaths provides path utilities for package storage.
type PackagePaths struct {
	prefix string
}

// NewPackagePaths creates a PackagePaths instance.
func NewPackagePaths(prefix string) *PackagePaths {
	return &PackagePaths{prefix: prefix}
}

// IpkDir returns the base directory for ipk files.
func (p *PackagePaths) IpkDir() string {
	return path.Join(p.prefix, "var", "ipk")
}

// IpkFile returns the path to the ipk archive file.
// Format: {prefix}/var/ipk/{name}/{name}_{version}_{os}_{arch}.ipk
func (p *PackagePaths) IpkFile(pkgName, pkgId string) string {
	return path.Join(p.IpkDir(), pkgName, pkgId+".ipk")
}

// IpkInstallDir returns the base directory for extracted packages.
func (p *PackagePaths) IpkInstallDir() string {
	return path.Join(p.prefix, "var", "ipk_install")
}

// IpkInstallPath returns the path to the extracted package directory.
// Format: {prefix}/var/ipk_install/{name}/{name}_{version}_{os}_{arch}/
func (p *PackagePaths) IpkInstallPath(pkgName, pkgId string) string {
	return path.Join(p.IpkInstallDir(), pkgName, pkgId)
}

// PackageDownload downloads a package from zonelet and extracts it.
// It returns the install path of the extracted package.
// The operation is idempotent - if the package is already downloaded and extracted,
// it returns the existing path.
func PackageDownload(pkgRef *inapi.AppSpecPackage) (string, error) {
	if pkgRef == nil || pkgRef.Name == "" {
		return "", fmt.Errorf("[PackageDownload] invalid package reference")
	}

	zoneLeaderAddr := ""
	if len(config.Config.Server.ZoneHosts) > 0 {
		zoneLeaderAddr = config.Config.Server.ZoneHosts[0]
	}
	if zoneLeaderAddr == "" {
		return "", fmt.Errorf("[PackageDownload] zone leader address not configured")
	}

	// Determine target OS and architecture
	targetOS := runtime.GOOS
	targetArch := runtime.GOARCH

	// Get architecture from docker driver info if available
	if info, ok := hoststatus.StatusSet.Load("docker"); ok {
		if driverInfo, ok := info.(*hostapi.DriverInfo); ok {
			if driverInfo.OS != "" {
				targetOS = driverInfo.OS
			}
			if driverInfo.Arch != "" {
				targetArch = driverInfo.Arch
			}
		}
	}

	// Query zonelet for matching package
	conn, err := client.Connect(zoneLeaderAddr, config.Config.Hostlet.AuthKey(), false)
	if err != nil {
		return "", fmt.Errorf("[PackageDownload] failed to connect to zonelet: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	zc := inapi.NewZoneServiceClient(conn)
	zic := inapi.NewZoneInternalServiceClient(conn)

	// Resolve the concrete package to download. The most specific (native
	// os/arch) release is preferred; the resolver falls back to a "src" (source,
	// any arch) and "all" (any os) release as needed. Version is the (possibly
	// shortened) spec version: "1.0" matches any 1.0.x (see zonelet.versionMatch),
	// and LatestOnly collapses the matches to the newest 1.0.N via semver.
	lister := packageLister(
		func(ctx context.Context, req *inapi.PackageListRequest) (*inapi.PackageListResponse, error) {
			return zc.PackageList(ctx, req)
		},
	)
	pkg, err := resolvePackage(ctx, lister, pkgRef.Name, pkgRef.Version, targetOS, targetArch)
	if err != nil {
		return "", fmt.Errorf("[PackageDownload] %w", err)
	}

	// Generate package ID
	pkgId := inapi.PackageId(pkg)
	if pkgId == "" {
		return "", fmt.Errorf("[PackageDownload] failed to generate package ID")
	}

	pkgPaths := NewPackagePaths(config.Prefix)
	pkgName := pkg.Metadata.Name
	ipkFile := pkgPaths.IpkFile(pkgName, pkgId)
	installPath := pkgPaths.IpkInstallPath(pkgName, pkgId)

	// Check if already extracted (idempotent)
	if _, err := os.Stat(installPath); err == nil {
		if err := ensurePackageDirMode(installPath); err != nil {
			return "", fmt.Errorf("[PackageDownload] failed to ensure install dir permissions: %w", err)
		}
		slog.Info("package already downloaded and extracted",
			"package_id", pkgId,
			"install_path", installPath)
		return installPath, nil
	}

	// Create directories
	if err := os.MkdirAll(path.Dir(ipkFile), 0755); err != nil {
		return "", fmt.Errorf("[PackageDownload] failed to create ipk directory: %w", err)
	}
	if err := os.MkdirAll(path.Dir(installPath), 0755); err != nil {
		return "", fmt.Errorf("[PackageDownload] failed to create install directory: %w", err)
	}

	// Download all chunks and merge into ipk file
	if pkg.File == nil || pkg.File.Size <= 0 || pkg.File.ChunkSize <= 0 {
		return "", fmt.Errorf("[PackageDownload] invalid package file metadata for %s", pkgId)
	}
	totalChunks := calcTotalChunks(pkg.File.Size, pkg.File.ChunkSize)

	slog.Info("downloading package",
		"name", pkg.Metadata.Name,
		"version", pkg.Release.Version,
		"package_id", pkgId,
		"size", pkg.File.Size,
		"chunks", totalChunks)

	// Create temp file for download
	tmpFile := ipkFile + ".tmp"
	f, err := os.Create(tmpFile)
	if err != nil {
		return "", fmt.Errorf("[PackageDownload] failed to create temp file: %w", err)
	}
	defer f.Close()
	defer os.Remove(tmpFile) // Clean up on failure

	for i := int64(0); i < totalChunks; i++ {
		ctx2, cancel2 := context.WithTimeout(context.Background(), 60*time.Second)

		chunkResp, err := zic.PackageChunk(ctx2, &inapi.PackageChunkRequest{
			Id:    pkgId,
			Index: i,
		})
		cancel2()

		if err != nil {
			return "", fmt.Errorf("[PackageDownload] failed to download chunk %d: %w", i, err)
		}

		if chunkResp.Chunk == nil || chunkResp.Chunk.Data == nil {
			return "", fmt.Errorf("[PackageDownload] chunk %d has no data", i)
		}

		// Verify CRC32
		if crc32Val := crc32.ChecksumIEEE(chunkResp.Chunk.Data); crc32Val != chunkResp.Chunk.Crc32 {
			return "", fmt.Errorf("[PackageDownload] chunk %d CRC32 mismatch", i)
		}

		// Write chunk to file
		if _, err := f.Write(chunkResp.Chunk.Data); err != nil {
			return "", fmt.Errorf("[PackageDownload] failed to write chunk %d: %w", i, err)
		}
	}

	// Ensure all data is written to disk
	if err := f.Sync(); err != nil {
		return "", fmt.Errorf("[PackageDownload] failed to sync file: %w", err)
	}
	f.Close()

	// Rename temp file to final file
	if err := os.Rename(tmpFile, ipkFile); err != nil {
		return "", fmt.Errorf("[PackageDownload] failed to rename ipk file: %w", err)
	}

	slog.Info("package downloaded, extracting",
		"package_id", pkgId,
		"ipk_file", ipkFile)

	if err := extractPackageAtomically(ipkFile, installPath); err != nil {
		return "", err
	}

	slog.Info("package ready",
		"package_id", pkgId,
		"install_path", installPath)

	return installPath, nil
}

// ensurePackageDirMode repairs restrictive permissions (e.g. 0700 left behind
// by os.MkdirTemp in earlier releases) so read-only bind mounts remain readable
// by non-root container users.
func ensurePackageDirMode(installPath string) error {
	info, err := os.Stat(installPath)
	if err != nil {
		return err
	}
	if info.IsDir() && info.Mode().Perm()&0555 != 0555 {
		return os.Chmod(installPath, 0755)
	}
	return nil
}

// extractPackageAtomically extracts ipkFile into a sibling staging directory
// and renames it to installPath so partial extractions never poison disk state.
func extractPackageAtomically(ipkFile, installPath string) error {
	tmpInstall, err := os.MkdirTemp(path.Dir(installPath), path.Base(installPath)+".tmp.*")
	if err != nil {
		return fmt.Errorf("[PackageDownload] failed to create staging dir: %w", err)
	}
	// os.MkdirTemp creates directories with mode 0700; widen before publishing so
	// non-root container tasks can traverse the read-only bind mount.
	if err := os.Chmod(tmpInstall, 0755); err != nil {
		_ = os.RemoveAll(tmpInstall)
		return fmt.Errorf("[PackageDownload] failed to chmod staging dir: %w", err)
	}
	if err := pkgbuild.Extract(ipkFile, tmpInstall); err != nil {
		_ = os.RemoveAll(tmpInstall)
		return fmt.Errorf("[PackageDownload] failed to extract package: %w", err)
	}
	if err := os.Rename(tmpInstall, installPath); err != nil {
		_ = os.RemoveAll(tmpInstall)
		if statErr := ensurePackageDirMode(installPath); statErr != nil {
			return fmt.Errorf("[PackageDownload] failed to publish install dir: %w", err)
		}
	}
	return nil
}

// packageLister mirrors inapi.ZoneServiceClient.PackageList (without the gRPC
// CallOption variadic) so the package-resolution logic can be unit-tested
// without a live gRPC connection.
type packageLister func(ctx context.Context, req *inapi.PackageListRequest) (*inapi.PackageListResponse, error)

// resolvePackage selects the package to install for (name, version, os, arch).
//
// It tries (os, arch) candidates in descending specificity and returns the
// first complete release found:
//
//	(native os, native arch) -> (native os, src) -> (all, native arch) -> (all, src)
//
// "src" is a source release that builds on any concrete arch (amd64, arm64);
// "all" is a release that is not OS-specific (sources, scripts, interpreted
// payloads) and thus runs on any OS. So a host always gets its native binary
// when one exists, degrading to a source and/or OS-agnostic release only when
// necessary. Each query uses LatestOnly, so the zonelet returns at most one
// item per (name, os, arch) -- the newest release on the requested (possibly
// shortened) version line, picked via semver.
//
// An RPC error aborts immediately: a transient failure should be retried by the
// caller's reconcile loop, not masked by a fallback. An incomplete upload
// (File.State != complete) likewise returns an error rather than silently
// falling through to a less specific release.
func resolvePackage(ctx context.Context, list packageLister,
	name, version, os, arch string,
) (*inapi.Package, error) {
	// Candidate values per axis in preference order. An empty native value
	// (no driver info yet) is skipped, falling straight to the wildcard.
	osValues := []string{os, pkgbuild.OSAll}
	archValues := []string{arch, pkgbuild.ArchSrc}

	var tried []string
	for _, o := range osValues {
		if o == "" {
			continue
		}
		for _, a := range archValues {
			if a == "" {
				continue
			}
			tried = append(tried, o+"/"+a)

			resp, err := list(ctx, &inapi.PackageListRequest{
				Name:       name,
				Version:    version,
				Os:         o,
				Arch:       a,
				LatestOnly: true,
			})
			if err != nil {
				return nil, fmt.Errorf(
					"failed to query package list (os %s, arch %s): %w",
					o,
					a,
					err,
				)
			}
			if len(resp.Items) == 0 {
				continue // no release for this (os, arch); try the next candidate
			}

			pkg := resp.Items[0]
			if pkg.File == nil || pkg.File.State != inapi.PackageFileStateComplete {
				return nil, fmt.Errorf(
					"package %s (os %s, arch %s) is not ready for download",
					name,
					o,
					a,
				)
			}
			return pkg, nil
		}
	}

	return nil, fmt.Errorf("package %s (version: %s, os: %s, arch: %s) not found, tried %s",
		name, version, os, arch, strings.Join(tried, ", "))
}

// calcTotalChunks calculates total chunks from file size and chunk size safely.
func calcTotalChunks(totalSize, chunkSize int64) int64 {
	if totalSize <= 0 || chunkSize <= 0 {
		return 0
	}
	return (totalSize-1)/chunkSize + 1
}

// EnsurePackages downloads and prepares all packages for an app.
// It returns a map of package name -> install path.
// Duplicate packages (same name and version) are skipped.
func EnsurePackages(app *inapi.AppInstance) (map[string]string, error) {
	if app == nil || app.Spec == nil {
		return nil, nil
	}

	packages := app.Spec.Packages
	if len(packages) == 0 {
		return nil, nil
	}

	result := make(map[string]string)
	seen := make(map[string]bool) // key: "name:version" for deduplication

	for _, pkgRef := range packages {
		if pkgRef == nil || pkgRef.Name == "" {
			continue
		}

		// Deduplicate by name:version
		key := pkgRef.Name + ":" + pkgRef.Version
		if seen[key] {
			continue
		}
		seen[key] = true

		installPath, err := PackageDownload(pkgRef)
		if err != nil {
			slog.Warn("failed to download package",
				"package", pkgRef.Name,
				"version", pkgRef.Version,
				"error", err)
			return nil, fmt.Errorf(
				"[EnsurePackages] failed to prepare package %s: %w",
				pkgRef.Name,
				err,
			)
		}

		result[pkgRef.Name] = installPath
		slog.Info("package ready for container",
			"package", pkgRef.Name,
			"install_path", installPath)
	}

	return result, nil
}
