package model

import (
	"archive/tar"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// buildContextTar produces an uncompressed tar stream of dir, which Docker's
// build endpoint accepts as a build context. It is intentionally conservative:
//
//   - the directory is resolved to an absolute path and symlink-evaluated first;
//   - symlinks whose target escapes the root are skipped, and symlinks
//     themselves are not followed into the archive;
//   - only regular files and directories are included.
//
// The tar is streamed through an io.Pipe so callers never materialise a large
// directory in memory.
func buildContextTar(dir string) (io.ReadCloser, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve build context %q: %w", dir, err)
	}
	root, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("resolve build context %q: %w", dir, err)
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("stat build context %q: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("build context %q is not a directory", dir)
	}

	pr, pw := io.Pipe()
	go func() {
		tw := tar.NewWriter(pw)
		werr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path == root {
				return nil
			}

			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)

			// Skip symlinks, and reject any entry (including a directory
			// reached through a symlink) that resolves outside the root.
			if d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if resolved, rerr := filepath.EvalSymlinks(path); rerr == nil {
				if rp, relErr := filepath.Rel(root, resolved); relErr == nil {
					if rp == ".." || strings.HasPrefix(rp, ".."+string(filepath.Separator)) {
						return nil
					}
				}
			}

			fi, err := d.Info()
			if err != nil {
				return err
			}
			if !fi.Mode().IsRegular() && !fi.IsDir() {
				return nil
			}

			hdr, err := tar.FileInfoHeader(fi, "")
			if err != nil {
				return err
			}
			hdr.Name = rel
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			if fi.IsDir() {
				return nil
			}

			f, err := os.Open(path)
			if err != nil {
				return err
			}
			_, err = io.Copy(tw, f)
			_ = f.Close()
			return err
		})

		if werr == nil {
			werr = tw.Close()
		} else {
			_ = tw.Close()
		}
		if werr != nil {
			_ = pw.CloseWithError(werr)
			return
		}
		_ = pw.Close()
	}()
	return pr, nil
}
