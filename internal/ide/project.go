package ide

import (
	"fmt"
	"os"
	"path/filepath"
)

func prepareIDEProject(folder string, extraDirs ...string) (string, error) {
	base, err := filepath.Abs(folder)
	if err != nil {
		return "", fmt.Errorf("resolve project directory: %w", err)
	}
	for _, dir := range append([]string{"src", "lib", "classes", "bin"}, extraDirs...) {
		if err := os.MkdirAll(filepath.Join(base, dir), 0o755); err != nil {
			return "", fmt.Errorf("create project directory: %w", err)
		}
	}
	return base, nil
}

func writeIDEFile(path, content string) error {
	err := createFile(path, content)
	if os.IsExist(err) {
		info, statErr := os.Stat(path)
		if statErr == nil && info.Mode().IsRegular() {
			fmt.Printf("[INFO] Keeping existing file: %s\n", path)
			return nil
		}
	}
	return err
}

func createFile(path, content string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = file.WriteString(content)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}
