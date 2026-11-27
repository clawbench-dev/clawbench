package apphost

import "os"

// ensureDir 建立目录（含父目录）。
func ensureDir(dir string) error {
	return os.MkdirAll(dir, 0o755)
}
