package apphost

import (
	"embed"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// builtinFS holds the sample apps that ship with the server. They are copied
// into {data-dir}/apps/ once, so an installation gets a working card without
// the user having to author one first.
//
//go:embed builtin
var builtinFS embed.FS

// builtinMarker records that the built-in apps were already offered. It lives
// next to the app directories (not inside one) so Registry.Reload ignores it.
//
// The marker is what keeps a deliberate deletion deleted: without it, every
// restart would resurrect an app the user removed on purpose.
const builtinMarker = ".builtin-seeded"

// SeedBuiltinApps copies the embedded sample apps into root on first run.
//
// An existing directory always wins: a user who edited the sample keeps their
// edits, and a user who deleted it gets it back only if the marker is missing.
func SeedBuiltinApps(root string) error {
	if _, err := os.Stat(filepath.Join(root, builtinMarker)); err == nil {
		return nil
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fmt.Errorf("create apps dir: %w", err)
	}

	entries, err := fs.ReadDir(builtinFS, "builtin")
	if err != nil {
		return fmt.Errorf("read embedded apps: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dest := filepath.Join(root, e.Name())
		if _, err := os.Stat(dest); err == nil {
			continue
		}
		if err := copyEmbeddedTree(filepath.Join("builtin", e.Name()), dest); err != nil {
			return fmt.Errorf("seed app %s: %w", e.Name(), err)
		}
	}

	if err := os.WriteFile(filepath.Join(root, builtinMarker), []byte("1\n"), 0o600); err != nil {
		return fmt.Errorf("write seed marker: %w", err)
	}
	return nil
}

func copyEmbeddedTree(src, dest string) error {
	return fs.WalkDir(builtinFS, src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := builtinFS.Open(path)
		if err != nil {
			return err
		}
		// 0644 is deliberate: these are static assets the server reads back and
		// serves; they contain no secrets.
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644) //nolint:gosec // public app assets
		if err != nil {
			_ = in.Close()
			return err
		}
		_, copyErr := io.Copy(out, in)
		if err := in.Close(); copyErr == nil {
			copyErr = err
		}
		if err := out.Close(); copyErr == nil {
			copyErr = err
		}
		return copyErr
	})
}
