package build

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Run executes a command and returns stdout, stderr, and error
func Run(cmd *exec.Cmd) (string, string, error) {
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// RunCommandDir executes a command in a specific directory
func RunCommandDir(dir, name string, args ...string) (string, string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	return Run(cmd)
}

// SamePath checks if two paths refer to the same location (case-insensitive on Windows)
func SamePath(a, b string) bool {
	ap, err := filepath.Abs(a)
	if err != nil {
		ap = a
	}
	bp, err := filepath.Abs(b)
	if err != nil {
		bp = b
	}
	return pathKey(ap) == pathKey(bp)
}

func pathKey(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

// Info prints an info message
func Info(f string, a ...any) {
	fmt.Printf("[INFO] "+f+"\n", a...)
}

// Ok prints a success message
func Ok(f string, a ...any) {
	fmt.Printf("[OK]   "+f+"\n", a...)
}
