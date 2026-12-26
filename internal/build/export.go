package build

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

// ExportDependencies resolves project dependencies and copies them to outputDir.
func ExportDependencies(sourceDir, outputDir string) error {
	absOutput, err := filepath.Abs(outputDir)
	if err != nil {
		return fmt.Errorf("resolve dependency output directory: %w", err)
	}
	if DetectMavenProject() {
		return MavenCopyDependenciesTo(absOutput)
	}

	roots, err := CollectJavaFiles(sourceDir)
	if err != nil {
		return err
	}
	project, err := resolveSources(roots, true)
	if err != nil {
		return err
	}
	dependencies, cleanup, err := CollectDeps(project.Sources)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
	}
	if len(dependencies) == 0 {
		return fmt.Errorf("no dependencies found to export")
	}
	return copyDependencies(absOutput, dependencies)
}

func CopyExplib(outDir string, deps []string) error {
	return copyDependencies(filepath.Join(outDir, "lib"), deps)
}

func copyDependencies(dir string, dependencies []string) error {
	// Check collisions before writing, even when the destination is also a source.
	seen := make(map[string]string)
	var unique []string
	for _, source := range dependencies {
		name := filepath.Base(source)
		key := pathKey(name)
		if previous, ok := seen[key]; ok {
			if SamePath(previous, source) {
				continue
			}
			a, err := fileDigest(previous)
			if err != nil {
				return err
			}
			b, err := fileDigest(source)
			if err != nil {
				return err
			}
			if a != b {
				return fmt.Errorf("dependencies with different contents share output name %q", name)
			}
			continue
		}
		seen[key] = source
		unique = append(unique, source)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create dependency output directory: %w", err)
	}
	for _, source := range unique {
		target := filepath.Join(dir, filepath.Base(source))
		if SamePath(source, target) {
			continue
		}
		if err := copyFile(source, target); err != nil {
			return fmt.Errorf("copy dependency %s: %w", source, err)
		}
	}
	Ok("Exported %d dependencies to %s", len(unique), dir)
	return nil
}

func fileDigest(path string) ([sha256.Size]byte, error) {
	var digest [sha256.Size]byte
	f, err := os.Open(path)
	if err != nil {
		return digest, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return digest, err
	}
	h.Sum(digest[:0])
	return digest, nil
}

func copyFile(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := stageFile(filepath.Dir(target), in)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	return os.Rename(tmp, target)
}

// Write beside the destination so only complete files are published by rename.
func stageFile(dir string, src io.Reader) (string, error) {
	out, err := os.CreateTemp(dir, ".ajava-*.tmp")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, src)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(out.Name())
		return "", err
	}
	return out.Name(), nil
}

// MavenCopyDependenciesTo resolves Maven's runtime dependency graph into dir.
func MavenCopyDependenciesTo(dir string) error {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve Maven dependency output directory: %w", err)
	}
	if err := os.MkdirAll(absolute, 0o755); err != nil {
		return fmt.Errorf("create Maven dependency output directory: %w", err)
	}
	mvnCmd := FindMavenCommand()
	Info("[MAVEN] Copying dependencies to %s", absolute)
	cmd := exec.Command(mvnCmd,
		"dependency:copy-dependencies",
		"-DoutputDirectory="+absolute,
		"-DincludeScope=runtime")
	out, errb, err := Run(cmd)
	if err != nil {
		return fmt.Errorf("Maven copy dependencies failed: %v\n%s\n%s", err, out, errb)
	}
	jars, err := collectJars(absolute)
	if err != nil {
		return fmt.Errorf("count exported Maven dependencies: %w", err)
	}
	Ok("Exported %d Maven dependencies to %s", len(jars), absolute)
	return nil
}
