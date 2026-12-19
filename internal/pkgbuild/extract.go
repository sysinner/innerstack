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

package pkgbuild

import (
	"archive/tar"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ulikunitz/xz"

	"github.com/sysinner/innerstack/v2/pkg/inapi"
)

// PackageHeaderMaxSize caps the JSON header block size in an .ipk file to
// prevent OOM allocations on malformed or malicious inputs.
const PackageHeaderMaxSize = 4 << 20

// Extract reads an .ipk package file and writes its contents into targetDir.
//
// IPK file format (mirrors Builder.writeIPK):
//   - Magic Number (4 bytes): "IPK1"
//   - Header Length (4 bytes): uint32, little-endian
//   - Header Block (JSON): inapi.Package
//   - Data Block: compressed tarball (xz/gzip/none)
//
// The compression format is taken from the header's Release.Compress. Directory
// modes, regular files and symlinks are preserved. All entries are created
// through an os.Root rooted at targetDir, which enforces at the syscall level
// that no path resolution can escape it, including through symlinks created by
// earlier entries or planted beforehand. On top of that, entry names must be
// relative and stay within targetDir, and symlink linknames must resolve
// within it (absolute linknames are rejected).
func Extract(ipkPath, targetDir string) error {
	f, err := os.Open(ipkPath)
	if err != nil {
		return fmt.Errorf("[pkgbuild.Extract] failed to open %s: %w", ipkPath, err)
	}
	defer f.Close()

	// Read and verify the magic number.
	magicBuf := make([]byte, 4)
	if _, err := io.ReadFull(f, magicBuf); err != nil {
		return fmt.Errorf("[pkgbuild.Extract] failed to read magic number: %w", err)
	}
	if string(magicBuf) != PackageMagic {
		return fmt.Errorf(
			"[pkgbuild.Extract] invalid ipk file %s: bad magic number (expected IPK1)",
			ipkPath,
		)
	}

	// Read the header length.
	var headerLen uint32
	if err := binary.Read(f, binary.LittleEndian, &headerLen); err != nil {
		return fmt.Errorf("[pkgbuild.Extract] failed to read header length: %w", err)
	}
	if headerLen == 0 || headerLen > PackageHeaderMaxSize {
		return fmt.Errorf("[pkgbuild.Extract] invalid header length: %d", headerLen)
	}

	// Read the JSON header block.
	headerBuf := make([]byte, headerLen)
	if _, err := io.ReadFull(f, headerBuf); err != nil {
		return fmt.Errorf("[pkgbuild.Extract] failed to read header block: %w", err)
	}

	var pkg inapi.Package
	if err := json.Unmarshal(headerBuf, &pkg); err != nil {
		return fmt.Errorf("[pkgbuild.Extract] failed to parse header block: %w", err)
	}

	// The remainder of the file is the (compressed) tarball.
	compress := ""
	if pkg.Release != nil {
		compress = pkg.Release.Compress
	}

	var tr *tar.Reader
	switch compress {
	case "gzip":
		gzr, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("[pkgbuild.Extract] failed to create gzip reader: %w", err)
		}
		defer gzr.Close()
		tr = tar.NewReader(gzr)

	case "xz":
		xzr, err := xz.NewReader(f)
		if err != nil {
			return fmt.Errorf("[pkgbuild.Extract] failed to create xz reader: %w", err)
		}
		tr = tar.NewReader(xzr)

	default:
		// Uncompressed tar.
		tr = tar.NewReader(f)
	}

	// Create the target directory.
	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		return fmt.Errorf("[pkgbuild.Extract] failed to resolve target directory: %w", err)
	}
	if err := os.MkdirAll(absTarget, 0755); err != nil {
		return fmt.Errorf("[pkgbuild.Extract] failed to create target directory: %w", err)
	}

	// Every entry is created through an os.Root: path resolution beneath the
	// root can never escape it, even when following a symlink created by an
	// earlier entry or planted in the target directory beforehand.
	root, err := os.OpenRoot(absTarget)
	if err != nil {
		return fmt.Errorf("[pkgbuild.Extract] failed to open target root %s: %w", absTarget, err)
	}
	defer root.Close()

	realTarget, err := filepath.EvalSymlinks(absTarget)
	if err != nil {
		return fmt.Errorf("[pkgbuild.Extract] failed to resolve target symlinks: %w", err)
	}

	sep := string(os.PathSeparator)
	withinDir := func(base, p string) bool {
		return p == base || strings.HasPrefix(p, base+sep)
	}
	hasSymlinkAncestor := func(relDir string) bool {
		if relDir == "." || relDir == "" {
			return false
		}
		cur := ""
		for _, part := range strings.Split(filepath.ToSlash(relDir), "/") {
			if part == "" || part == "." {
				continue
			}
			if cur == "" {
				cur = part
			} else {
				cur = filepath.Join(cur, part)
			}
			if fi, err := root.Lstat(cur); err == nil && fi.Mode()&os.ModeSymlink != 0 {
				return true
			}
		}
		return false
	}

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("[pkgbuild.Extract] failed to read tar header: %w", err)
		}

		// Security: entry names must resolve within the target directory.
		name := filepath.Clean(header.Name)
		if filepath.IsAbs(name) || strings.HasPrefix(name, "..") {
			return fmt.Errorf("[pkgbuild.Extract] path traversal detected: %s", header.Name)
		}

		switch header.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, os.FileMode(header.Mode)); err != nil {
				return fmt.Errorf("[pkgbuild.Extract] failed to create directory %s: %w", name, err)
			}

		case tar.TypeReg:
			if err := root.MkdirAll(filepath.Dir(name), 0755); err != nil {
				return fmt.Errorf(
					"[pkgbuild.Extract] failed to create parent directory for %s: %w",
					name,
					err,
				)
			}
			outFile, err := root.OpenFile(
				name,
				os.O_CREATE|os.O_WRONLY|os.O_TRUNC,
				os.FileMode(header.Mode),
			)
			if err != nil {
				return fmt.Errorf("[pkgbuild.Extract] failed to create file %s: %w", name, err)
			}
			if _, err := io.Copy(outFile, tr); err != nil {
				outFile.Close()
				return fmt.Errorf("[pkgbuild.Extract] failed to write file %s: %w", name, err)
			}
			outFile.Close()

		case tar.TypeSymlink:
			// A linkname is resolved relative to the entry's parent directory;
			// an absolute linkname always points at the host filesystem.
			if filepath.IsAbs(header.Linkname) {
				return fmt.Errorf(
					"[pkgbuild.Extract] symlink with absolute linkname rejected: %s -> %s",
					header.Name,
					header.Linkname,
				)
			}
			parentDir := filepath.Dir(name)
			// Reject symlink entries whose parent traverses an existing symlink
			// so chained symlinks (e.g. a/b/c -> ../.., then a/b/c/esc -> ../../..)
			// cannot smuggle a link pointing outside targetDir.
			if hasSymlinkAncestor(parentDir) {
				return fmt.Errorf(
					"[pkgbuild.Extract] symlink through symlinked parent rejected: %s -> %s",
					header.Name,
					header.Linkname,
				)
			}
			if parentDir != "." {
				if err := root.MkdirAll(parentDir, 0755); err != nil {
					return fmt.Errorf(
						"[pkgbuild.Extract] failed to create parent directory for symlink %s: %w",
						name,
						err,
					)
				}
			}
			realParent, err := filepath.EvalSymlinks(filepath.Join(absTarget, parentDir))
			if err != nil || !withinDir(realTarget, realParent) {
				return fmt.Errorf("[pkgbuild.Extract] symlink parent escape detected: %s -> %s",
					header.Name, header.Linkname)
			}
			// Root blocks writing through a symlink that leaves the target
			// directory, but the created link itself must not point outside
			// either.
			resolved := filepath.Clean(filepath.Join(realParent, header.Linkname))
			if !withinDir(realTarget, resolved) {
				return fmt.Errorf("[pkgbuild.Extract] symlink path traversal detected: %s -> %s",
					header.Name, header.Linkname)
			}
			// Replace a symlink left over by a previous extraction of the
			// same package so re-extraction stays idempotent.
			if fi, err := root.Lstat(name); err == nil && fi.Mode()&os.ModeSymlink != 0 {
				if err := root.Remove(name); err != nil {
					return fmt.Errorf(
						"[pkgbuild.Extract] failed to replace symlink %s: %w",
						name,
						err,
					)
				}
			}
			if err := root.Symlink(header.Linkname, name); err != nil {
				return fmt.Errorf("[pkgbuild.Extract] failed to create symlink %s: %w", name, err)
			}
			// Verify the created symlink does not resolve outside realTarget via
			// another pre-existing symlink (e.g. d/sub -> .., link -> d/sub/../etc).
			if evalTarget, err := filepath.EvalSymlinks(filepath.Join(realTarget, name)); err == nil &&
				!withinDir(realTarget, evalTarget) {
				_ = root.Remove(name)
				return fmt.Errorf("[pkgbuild.Extract] chained symlink escape detected: %s -> %s",
					header.Name, header.Linkname)
			}
		}
	}

	return nil
}
