package build

import (
	"archive/zip"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// BuildRuntimeAppImage creates a jlink runtime and packages app-image with jpackage.
func BuildRuntimeAppImage(
	jarPath, outDir, appName, mainClass, runtimeImageDir, distDir, javaOpts, addModules string,
	winConsole bool,
) error {
	jarAbs, err := filepath.Abs(jarPath)
	if err != nil {
		return fmt.Errorf("resolve jar path: %w", err)
	}
	jarName := filepath.Base(jarAbs)

	if strings.TrimSpace(appName) == "" {
		appName = strings.TrimSuffix(jarName, filepath.Ext(jarName))
	}
	if strings.TrimSpace(runtimeImageDir) == "" {
		runtimeImageDir = filepath.Join(outDir, "runtime")
	}
	if strings.TrimSpace(distDir) == "" {
		distDir = filepath.Join(outDir, "dist")
	}
	if !filepath.IsLocal(appName) || filepath.Base(appName) != appName || appName == "." {
		return fmt.Errorf("invalid runtime application name %q", appName)
	}
	imageName := appName
	if runtime.GOOS == "darwin" {
		imageName += ".app"
	}
	appDir := filepath.Join(distDir, imageName)
	for _, path := range []string{runtimeImageDir, appDir} {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("runtime output already exists: %s; choose a new output path", path)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("inspect runtime output: %w", err)
		}
	}

	if err := mustHave("jdeps", "jlink", "jpackage"); err != nil {
		return err
	}

	// Keep jpackage's input separate from its destination and unrelated files.
	parent := filepath.Dir(runtimeImageDir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("create runtime parent dir: %w", err)
	}
	work, err := os.MkdirTemp(parent, ".ajava-runtime-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	input := filepath.Join(work, "input")
	detectedMain, libs, err := prepareRuntimeInput(jarAbs, input)
	if err != nil {
		return err
	}
	if strings.TrimSpace(mainClass) == "" {
		mainClass = detectedMain
	}
	if mainClass == "" {
		return fmt.Errorf("no Main-Class in %s; specify -runtime-main-class", jarName)
	}
	modules, err := detectModules(filepath.Join(input, jarName), libs)
	if err != nil {
		return err
	}
	modules = mergeModuleList(modules, addModules)
	Info("[RUNTIME] Modules for jlink: %s", modules)

	stagedRuntime := filepath.Join(work, "runtime")
	jlinkArgs := []string{
		"--add-modules", modules,
		"--strip-debug",
		"--compress=2",
		"--no-header-files",
		"--no-man-pages",
		"--output", stagedRuntime,
	}
	Info("[RUNTIME] Running jlink...")
	if out, errb, err := Run(exec.Command("jlink", jlinkArgs...)); err != nil {
		return fmt.Errorf("jlink failed: %v\n%s\n%s", err, out, errb)
	}

	if err := os.MkdirAll(distDir, 0o755); err != nil {
		return fmt.Errorf("create dist dir: %w", err)
	}
	stagedDist, err := os.MkdirTemp(distDir, ".ajava-dist-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stagedDist)
	jpackageArgs := []string{
		"--type", "app-image",
		"--name", appName,
		"--input", input,
		"--main-jar", jarName,
		"--main-class", mainClass,
		"--runtime-image", stagedRuntime,
		"--dest", stagedDist,
	}
	for _, opt := range splitJavaOptions(javaOpts) {
		jpackageArgs = append(jpackageArgs, "--java-options", opt)
	}
	if runtime.GOOS == "windows" && winConsole {
		jpackageArgs = append(jpackageArgs, "--win-console")
	}

	Info("[RUNTIME] Running jpackage...")
	if out, errb, err := Run(exec.Command("jpackage", jpackageArgs...)); err != nil {
		return fmt.Errorf("jpackage failed: %v\n%s\n%s", err, out, errb)
	}

	if err := os.Rename(stagedRuntime, runtimeImageDir); err != nil {
		return fmt.Errorf("publish runtime: %w", err)
	}
	if err := os.Rename(filepath.Join(stagedDist, imageName), appDir); err != nil {
		if rollbackErr := os.Rename(runtimeImageDir, stagedRuntime); rollbackErr != nil {
			return fmt.Errorf("publish application: %w; runtime remains at %s: %v", err, runtimeImageDir, rollbackErr)
		}
		return fmt.Errorf("publish application: %w", err)
	}
	Ok("[RUNTIME] App image created: %s", appDir)
	return nil
}

func mustHave(cmds ...string) error {
	for _, c := range cmds {
		if _, err := exec.LookPath(c); err != nil {
			return fmt.Errorf("%s command not found in PATH", c)
		}
	}
	return nil
}

func prepareRuntimeInput(jarPath, input string) (string, []string, error) {
	if err := os.Mkdir(input, 0o755); err != nil {
		return "", nil, err
	}
	staged := filepath.Join(input, filepath.Base(jarPath))
	if err := copyFile(jarPath, staged); err != nil {
		return "", nil, fmt.Errorf("stage application JAR: %w", err)
	}
	archive, err := zip.OpenReader(staged)
	if err != nil {
		return "", nil, fmt.Errorf("open application JAR: %w", err)
	}
	defer archive.Close()
	var mainClass, classPath string
	for _, file := range archive.File {
		if strings.EqualFold(file.Name, "META-INF/MANIFEST.MF") {
			mainClass, classPath, err = ReadManifest(file)
			if err != nil {
				return "", nil, err
			}
			break
		}
	}

	var libs []string
	for _, entry := range strings.Fields(classPath) {
		path, err := url.PathUnescape(entry)
		if err != nil || !filepath.IsLocal(path) || !strings.EqualFold(filepath.Ext(path), ".jar") {
			return "", nil, fmt.Errorf("runtime needs a relative JAR Class-Path entry, got %q", entry)
		}
		target := filepath.Join(input, path)
		if SamePath(staged, target) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", nil, err
		}
		if err := copyFile(filepath.Join(filepath.Dir(jarPath), path), target); err != nil {
			return "", nil, fmt.Errorf("stage runtime dependency %s: %w", entry, err)
		}
		libs = append(libs, target)
	}
	return mainClass, libs, nil
}

var jdepsVersion = regexp.MustCompile(`(?m)^(\d+)(?:[.\-+\s]|$)`)

func detectModules(jarPath string, libs []string) (string, error) {
	version, stderr, err := Run(exec.Command("jdeps", "--version"))
	if err != nil {
		return "", fmt.Errorf("query jdeps version: %w: %s", err, stderr)
	}
	match := jdepsVersion.FindStringSubmatch(version)
	if match == nil {
		return "", fmt.Errorf("unrecognized jdeps version %q", strings.TrimSpace(version))
	}
	args := []string{
		"--ignore-missing-deps",
		"--multi-release", match[1],
		"--recursive",
		"--print-module-deps",
	}

	nested, analysisJar, cleanup, err := collectRuntimeDependencyJars(jarPath)
	if err != nil {
		return "", err
	}
	if cleanup != nil {
		defer cleanup()
	}
	libs = append(libs, nested...)
	if len(libs) > 0 {
		args = append(args, "--class-path", strings.Join(libs, string(os.PathListSeparator)))
	}
	args = append(args, analysisJar)

	out, errb, err := Run(exec.Command("jdeps", args...))
	if err != nil {
		return "", fmt.Errorf("jdeps failed: %v\n%s\n%s", err, out, errb)
	}

	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" {
			return line, nil
		}
	}
	return "", fmt.Errorf("jdeps returned empty module list")
}

func collectRuntimeDependencyJars(jarPath string) ([]string, string, func(), error) {
	var jars []string
	archive, err := zip.OpenReader(jarPath)
	if err != nil {
		return nil, "", nil, fmt.Errorf("open application JAR for module analysis: %w", err)
	}
	var nested []*zip.File
	var appClasses []*zip.File
	for _, file := range archive.File {
		name := strings.ToUpper(filepath.ToSlash(file.Name))
		if strings.HasSuffix(name, ".JAR") && (strings.HasPrefix(name, "BOOT-INF/LIB/") || strings.HasPrefix(name, "WEB-INF/LIB/") || strings.HasPrefix(name, "LIB/")) {
			nested = append(nested, file)
		}
		if strings.HasSuffix(name, ".CLASS") && (strings.HasPrefix(name, "BOOT-INF/CLASSES/") || strings.HasPrefix(name, "WEB-INF/CLASSES/")) {
			appClasses = append(appClasses, file)
		}
	}
	if len(nested) == 0 && len(appClasses) == 0 {
		if err := archive.Close(); err != nil {
			return nil, "", nil, fmt.Errorf("close application JAR: %w", err)
		}
		return jars, jarPath, nil, nil
	}
	tempDir, err := os.MkdirTemp("", "asu-jdeps-deps-")
	if err != nil {
		archive.Close()
		return nil, "", nil, fmt.Errorf("create nested dependency workspace: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(tempDir) }
	for i, file := range nested {
		rc, err := file.Open()
		if err != nil {
			archive.Close()
			cleanup()
			return nil, "", nil, fmt.Errorf("open nested dependency %s: %w", file.Name, err)
		}
		name := fmt.Sprintf("%04d-%s", i, filepath.Base(file.Name))
		path := filepath.Join(tempDir, name)
		out, err := os.Create(path)
		if err == nil {
			_, err = io.Copy(out, rc)
			if closeErr := out.Close(); err == nil {
				err = closeErr
			}
		}
		rc.Close()
		if err != nil {
			archive.Close()
			cleanup()
			return nil, "", nil, fmt.Errorf("extract nested dependency %s: %w", file.Name, err)
		}
		jars = append(jars, path)
	}
	analysisJar := jarPath
	if len(appClasses) > 0 {
		appJarPath := filepath.Join(tempDir, "application-classes.jar")
		appJar, err := os.Create(appJarPath)
		if err != nil {
			archive.Close()
			cleanup()
			return nil, "", nil, fmt.Errorf("create extracted application classes JAR: %w", err)
		}
		zipWriter := zip.NewWriter(appJar)
		for _, file := range appClasses {
			entryName := filepath.ToSlash(file.Name)
			for _, prefix := range []string{"BOOT-INF/classes/", "WEB-INF/classes/"} {
				if strings.HasPrefix(strings.ToUpper(entryName), strings.ToUpper(prefix)) {
					entryName = entryName[len(prefix):]
					break
				}
			}
			rc, err := file.Open()
			if err != nil {
				zipWriter.Close()
				appJar.Close()
				archive.Close()
				cleanup()
				return nil, "", nil, fmt.Errorf("open application class %s: %w", file.Name, err)
			}
			writer, err := zipWriter.Create(entryName)
			if err == nil {
				_, err = io.Copy(writer, rc)
			}
			rc.Close()
			if err != nil {
				zipWriter.Close()
				appJar.Close()
				archive.Close()
				cleanup()
				return nil, "", nil, fmt.Errorf("copy application class %s: %w", file.Name, err)
			}
		}
		if err := zipWriter.Close(); err != nil {
			appJar.Close()
			archive.Close()
			cleanup()
			return nil, "", nil, fmt.Errorf("finish extracted application classes JAR: %w", err)
		}
		if err := appJar.Close(); err != nil {
			archive.Close()
			cleanup()
			return nil, "", nil, fmt.Errorf("close extracted application classes JAR: %w", err)
		}
		analysisJar = appJarPath
	}
	if err := archive.Close(); err != nil {
		cleanup()
		return nil, "", nil, fmt.Errorf("close application JAR: %w", err)
	}
	return jars, analysisJar, cleanup, nil
}

func splitJavaOptions(v string) []string {
	parts := strings.FieldsFunc(v, func(r rune) bool {
		return r == ';' || r == '\n'
	})
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func mergeModuleList(detected, extra string) string {
	set := map[string]struct{}{}
	add := func(list string) {
		for _, it := range strings.Split(list, ",") {
			it = strings.TrimSpace(it)
			if it != "" {
				set[it] = struct{}{}
			}
		}
	}
	add(detected)
	add(extra)

	mods := make([]string, 0, len(set))
	for m := range set {
		mods = append(mods, m)
	}
	sort.Strings(mods)
	return strings.Join(mods, ",")
}
