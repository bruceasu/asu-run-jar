package build

import (
	"archive/zip"
	"bufio"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// CollectJavaFiles 收集指定目录下的所有 Java 文件
func CollectJavaFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".java") {
			ap, err := filepath.Abs(p)
			if err != nil {
				return err
			}
			files = append(files, ap)
		}
		return nil
	})
	return files, err
}

var pkgRe = regexp.MustCompile(`(?m)^\s*package\s+([a-zA-Z0-9_\.]+)\s*;`)

// InferMainFromSingle 从单个 Java 文件推断主类名
func InferMainFromSingle(srcRoot, onlyFile string) (string, error) {
	b, err := os.ReadFile(onlyFile)
	if err != nil {
		return "", err
	}
	class := strings.TrimSuffix(filepath.Base(onlyFile), filepath.Ext(onlyFile))
	if m := pkgRe.FindSubmatch(b); len(m) == 2 {
		return string(m[1]) + "." + class, nil
	}
	return class, nil
}

func findJavaSourceForClass(javaFiles []string, className string) string {
	className = strings.TrimSpace(className)
	if className == "" {
		return ""
	}
	if i := strings.IndexByte(className, '$'); i >= 0 {
		className = className[:i]
	}
	for _, source := range javaFiles {
		baseName := strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))
		qualifiedName := baseName
		if data, err := os.ReadFile(source); err == nil {
			if match := pkgRe.FindSubmatch(data); len(match) == 2 {
				qualifiedName = string(match[1]) + "." + baseName
			}
		}
		if qualifiedName == className {
			return source
		}
	}
	return ""
}

// JavacCompile 编译 Java 源文件
func JavacCompile(javaFiles []string, out string, deps []string) error {
	return JavacCompileWithOptions(javaFiles, out, deps, nil)
}

// JavacCompileWithOptions compiles source files with additional javac flags.
func JavacCompileWithOptions(javaFiles []string, out string, deps, options []string) error {
	return JavacCompileWithCompiler("javac", javaFiles, out, deps, options)
}

// JavacCompileWithCompiler compiles sources using a specified javac executable.
func JavacCompileWithCompiler(compiler string, javaFiles []string, out string, deps, options []string) error {
	argsFile, err := os.CreateTemp("", "javac-sources-*.txt")
	if err != nil {
		return fmt.Errorf("create temp args file: %w", err)
	}
	defer os.Remove(argsFile.Name())

	for _, f := range javaFiles {
		// javac parses argument files itself, including quotes and backslashes.
		quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(f)
		if _, err := fmt.Fprintf(argsFile, "\"%s\"\n", quoted); err != nil {
			argsFile.Close()
			return fmt.Errorf("write javac arguments: %w", err)
		}
	}
	if err := argsFile.Close(); err != nil {
		return err
	}

	cp := []string{out}
	cp = append(cp, deps...)

	// 打印 javac 命令
	fmt.Println("[INFO] javac command:")
	fmt.Print("javac  -parameters -encoding utf-8 -d ", out, " -cp ", strings.Join(cp, string(os.PathListSeparator)), " @"+argsFile.Name())
	fmt.Println()

	args := []string{"-parameters", "-encoding", "utf-8", "-d", out, "-cp", strings.Join(cp, string(os.PathListSeparator))}
	args = append(args, options...)
	args = append(args, "@"+argsFile.Name())
	cmd := exec.Command(compiler, args...)
	outb, errb, err := Run(cmd)
	if err != nil {
		return fmt.Errorf("javac failed: %v\n%s\n%s", err, outb, errb)
	}
	return nil
}

// BuildJavaProject 处理普通 Java 项目的完整构建流程
func BuildJavaProject(
	srcDir, outDir, jarName, mainFQCN string,
	skipJar, staticMode, expLib bool,
) (jarPath, mainClass string, err error) {
	// 收集源码
	javaFiles, err := CollectJavaFiles(srcDir)
	if err != nil {
		return "", "", err
	}
	if len(javaFiles) == 0 {
		return "", "", fmt.Errorf("no .java files under %q", srcDir)
	}
	rootJavaFiles := append([]string(nil), javaFiles...)
	var scriptFiles []ScriptFile
	var compileOptions []string
	seenSources := map[string]bool{}
	for index := 0; index < len(javaFiles); index++ {
		source := javaFiles[index]
		key := filepath.Clean(source)
		if seenSources[key] {
			continue
		}
		seenSources[key] = true
		directives, err := ReadScriptDirectives(source)
		if err != nil {
			return "", "", err
		}
		javaFiles = append(javaFiles, directives.Sources...)
		scriptFiles = append(scriptFiles, directives.Files...)
		compileOptions = append(compileOptions, directives.CompileOptions...)
	}
	javaFiles = uniquePaths(javaFiles)
	// 推断/获取主类
	mainClass = strings.TrimSpace(mainFQCN)
	if mainClass == "" {
		if len(rootJavaFiles) == 1 {
			mc, err := InferMainFromSingle(srcDir, rootJavaFiles[0])
			if err != nil {
				return "", "", fmt.Errorf("failed to infer main class: %w", err)
			}
			mainClass = mc
			Info("[MAIN] Single source; inferred main: %s", mainClass)
		} else {
			Info("[HINT] Multiple source files detected. Set -main com.example.Main if you want a runnable JAR.")
		}
	}
	deps, cleanupDeps, err := CollectDeps(javaFiles)
	if err != nil {
		return "", "", err
	}
	if cleanupDeps != nil {
		defer cleanupDeps()
	}

	// 创建输出目录
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", "", fmt.Errorf("create out dir: %w", err)
	}

	classesDir := filepath.Join(filepath.Dir(srcDir), "classes")
	if err := os.MkdirAll(classesDir, 0755); err != nil {
		return "", "", fmt.Errorf("create classes directory: %w", err)
	}

	// 编译
	if err := JavacCompileWithOptions(javaFiles, classesDir, deps, compileOptions); err != nil {
		return "", "", err
	}
	if err := CopyScriptFiles(classesDir, scriptFiles); err != nil {
		return "", "", err
	}
	Ok("Compiled %d source file(s) to %s", len(javaFiles), classesDir)

	// 打 JAR（可选）
	if !skipJar && mainClass != "" {
		jarPath = filepath.Join(outDir, jarName)
		if err := BuildJar(jarPath, classesDir, mainClass, staticMode, deps); err != nil {
			return "", "", err
		}
		Ok("Built runnable JAR: %s", jarPath)
		Info(`[RUN] java -jar "%s"`, jarPath)
	} else {
		mainClassHint := mainClass
		if mainClassHint == "" {
			mainClassHint = "YourMainClass"
		}
		Info(`[RUN] java -cp "%s" %s`, classesDir, mainClassHint)
	}

	// 导出依赖
	if expLib {
		if err := CopyExplib(outDir, deps); err != nil {
			return "", "", err
		}
	}

	return jarPath, mainClass, nil
}

// CollectDeps 收集依赖：lib/**/*.jar + dep.lib
func CollectDeps(javaFiles []string) ([]string, func(), error) {
	var deps []string
	var mavenSpecs []MavenDependency

	// 1. lib/**/*.jar
	filepath.WalkDir("lib", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".jar") {
			abs, _ := filepath.Abs(p)
			deps = append(deps, abs)
		}
		return nil
	})

	// 2. dep.lib
	depFile := "dep.lib"
	if b, err := os.ReadFile(depFile); err == nil {
		scanner := bufio.NewScanner(bytes.NewReader(b))
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}

			if spec, ok := ParseMavenDependency(line); ok {
				mavenSpecs = append(mavenSpecs, spec)
				continue
			}

			// 绝对路径
			if filepath.IsAbs(line) {
				if _, err := os.Stat(line); err == nil {
					deps = append(deps, line)
				} else {
					fmt.Printf("[WARN] dependency not found: %s\n", line)
				}
				continue
			}

			// 相对路径
			if _, err := os.Stat(line); err == nil {
				abs, _ := filepath.Abs(line)
				deps = append(deps, abs)
			} else {
				home, _ := os.UserHomeDir()
				alt := filepath.Join(home, ".m2", "repository", line)
				if _, err := os.Stat(alt); err == nil {
					deps = append(deps, alt)
				} else {
					fmt.Printf("[WARN] dependency not found: %s\n", line)
				}
			}
		}
		if err := scanner.Err(); err != nil {
			return nil, nil, fmt.Errorf("read dep.lib: %w", err)
		}
	}

	declarations, err := CollectJavaDependencyDeclarations(javaFiles)
	if err != nil {
		return nil, nil, err
	}
	mavenSpecs = append(mavenSpecs, declarations.Maven...)
	deps = append(deps, declarations.Jars...)

	resolved, cleanup, err := ResolveMavenDependencies(mavenSpecs)
	if err != nil {
		return nil, nil, err
	}
	deps = append(deps, resolved...)

	fmt.Println("[INFO] Collected dependencies:")
	for _, d := range deps {
		fmt.Println("   ", d)
	}
	return deps, cleanup, nil
}

// CollectScriptDependencies resolves //DEPS declarations from the script and
// its recursively included sources. Local paths are relative to each declaring
// source; Maven resolution uses the main script directory.
func CollectScriptDependencies(source string) ([]string, func(), error) {
	absSource, err := filepath.Abs(source)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve script path: %w", err)
	}
	sources, err := ResolveScriptSources(absSource)
	if err != nil {
		return nil, nil, err
	}
	declarations, err := CollectJavaDependencyDeclarations(sources)
	if err != nil {
		return nil, nil, err
	}
	deps := append([]string(nil), declarations.Jars...)
	resolved, cleanup, err := ResolveMavenDependenciesInDir(declarations.Maven, filepath.Dir(absSource))
	if err != nil {
		return nil, nil, err
	}
	return append(deps, resolved...), cleanup, nil
}

// BuildJar 构建 JAR 文件
func BuildJar(jarPath, classesDir, mainClass string, staticMode bool, deps []string) error {
	manifest, err := os.CreateTemp("", "MANIFEST-*.mf")
	if err != nil {
		return fmt.Errorf("create manifest: %w", err)
	}
	defer os.Remove(manifest.Name())
	if err := manifest.Close(); err != nil {
		return err
	}

	if err := WriteManifest(manifest.Name(), mainClass, deps, staticMode); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	if staticMode {
		return BuildFatJar(jarPath, classesDir, manifest.Name(), deps)
	}

	// 普通 JAR
	cmd := exec.Command("jar", "cfm", jarPath, manifest.Name(), "-C", classesDir, ".")
	outb, errb, err := Run(cmd)
	if err != nil {
		hint := ""
		if runtime.GOOS == "windows" {
			hint = "\n(Hint: ensure a JDK is in PATH so 'jar' is available)"
		}
		return fmt.Errorf("jar failed: %v%s\n%s\n%s", err, hint, outb, errb)
	}
	// 写 META-INF/dependencies.lib
	if len(deps) > 0 {
		tmpDir, err := os.MkdirTemp("", "ajava-jar-deps-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmpDir)
		metaInf := filepath.Join(tmpDir, "META-INF")
		if err := os.MkdirAll(metaInf, 0755); err != nil {
			return err
		}
		depFile := filepath.Join(metaInf, "dependencies.lib")
		var contents strings.Builder
		for _, d := range deps {
			fmt.Fprintln(&contents, "lib/"+filepath.Base(d))
		}
		if err := os.WriteFile(depFile, []byte(contents.String()), 0o644); err != nil {
			return err
		}

		cmd = exec.Command("jar", "uf", jarPath, "-C", tmpDir, "META-INF/dependencies.lib")
		if outb, errb, err := Run(cmd); err != nil {
			return fmt.Errorf("write JAR dependency list: %w\n%s\n%s", err, outb, errb)
		}
	}
	return nil
}

// WriteManifest 写入 MANIFEST.MF 文件
func WriteManifest(path, mainClass string, deps []string, staticMode bool) error {
	//fmt.Println("Deps: ")
	//fmt.Println(deps)
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "Manifest-Version: 1.0\r\n")
	fmt.Fprintf(&buf, "Main-Class: %s\r\n", mainClass)
	if !staticMode && len(deps) > 0 {
		var entries []string
		for _, d := range deps {
			entry := (&url.URL{Path: "lib/" + filepath.Base(d)}).String()
			entries = append(entries, entry)
		}
		line := "Class-Path: " + strings.Join(entries, " ")
		for len(line) > 70 {
			buf.WriteString(line[:70] + "\r\n")
			line = " " + line[70:]
		}
		buf.WriteString(line + "\r\n")
	}

	buf.WriteString("\r\n") // manifest 结束必须有空行
	//fmt.Printf("[INFO] Generated MANIFEST.MF(%s):\n%s\n", path, buf.String())
	return os.WriteFile(path, buf.Bytes(), 0644)
}

// BuildFatJar 构建 Fat JAR（包含所有依赖）
func BuildFatJar(jarPath, classesDir, manifest string, deps []string) error {
	workspace, err := os.MkdirTemp("", "ajava-fat-jar-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workspace)
	mainJar := filepath.Join(workspace, "main.jar")
	if out, stderr, err := Run(exec.Command("jar", "cfm", mainJar, manifest, "-C", classesDir, ".")); err != nil {
		return fmt.Errorf("create application JAR: %w\n%s\n%s", err, out, stderr)
	}

	// Assemble beside the destination so a failed merge preserves any old JAR.
	out, err := os.CreateTemp(filepath.Dir(jarPath), ".ajava-fat-*.jar")
	if err != nil {
		return fmt.Errorf("create fat JAR: %w", err)
	}
	defer os.Remove(out.Name())
	defer out.Close()
	zw := zip.NewWriter(out)
	defer zw.Close()
	services := make(map[string][]string)
	seen := make(map[string]bool)
	if err := mergeJar(mainJar, zw, services, seen, true); err != nil {
		return err
	}
	for _, dependency := range deps {
		if err := mergeJar(dependency, zw, services, seen, false); err != nil {
			return fmt.Errorf("merge dependency %s: %w", dependency, err)
		}
	}
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		providers := make(map[string]bool)
		for _, provider := range services[name] {
			if providers[provider] {
				continue
			}
			providers[provider] = true
			if _, err := fmt.Fprintln(w, provider); err != nil {
				return err
			}
		}
	}
	w, err := zw.Create("META-INF/dependencies-static.lib")
	if err != nil {
		return err
	}
	for _, dependency := range deps {
		if _, err := fmt.Fprintln(w, "lib/"+filepath.Base(dependency)); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("finish fat JAR: %w", err)
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(out.Name(), jarPath); err != nil {
		return fmt.Errorf("publish fat JAR: %w", err)
	}
	return nil
}

// mergeJar keeps the application's entries first and merges service providers.
// Dependency signatures and indexes are invalid after repackaging.
func mergeJar(path string, zw *zip.Writer, services map[string][]string, seen map[string]bool, keepManifest bool) error {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer archive.Close()
	for _, file := range archive.File {
		if file.FileInfo().IsDir() {
			continue
		}
		name := file.Name
		lower := strings.ToLower(name)
		if lower == "meta-inf/dependencies-static.lib" {
			continue
		}
		if !keepManifest {
			if lower == "meta-inf/manifest.mf" || lower == "meta-inf/index.list" {
				continue
			}
			if strings.HasPrefix(lower, "meta-inf/") && !strings.Contains(strings.TrimPrefix(lower, "meta-inf/"), "/") {
				ext := strings.ToLower(filepath.Ext(name))
				if ext == ".sf" || ext == ".rsa" || ext == ".dsa" || ext == ".ec" || strings.HasPrefix(lower, "meta-inf/sig-") {
					continue
				}
			}
		}
		isService := strings.HasPrefix(lower, "meta-inf/services/")
		if !isService && seen[name] {
			continue
		}
		rc, err := file.Open()
		if err != nil {
			return fmt.Errorf("open %s: %w", name, err)
		}
		if isService {
			scanner := bufio.NewScanner(rc)
			for scanner.Scan() {
				provider, _, _ := strings.Cut(scanner.Text(), "#")
				provider = strings.TrimSpace(provider)
				if provider != "" {
					services[name] = append(services[name], provider)
				}
			}
			err = scanner.Err()
		} else {
			var w io.Writer
			w, err = zw.Create(name)
			if err == nil {
				_, err = io.Copy(w, rc)
			}
			seen[name] = true
		}
		closeErr := rc.Close()
		if err != nil {
			return fmt.Errorf("copy %s: %w", name, err)
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

// CopyExplib copies dependencies beside the output JAR and reports failures.
func CopyExplib(outDir string, deps []string) error {
	libDir := filepath.Join(outDir, "lib")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		return fmt.Errorf("create dependency directory: %w", err)
	}
	written := make(map[string][]byte)
	for _, dependency := range deps {
		data, err := os.ReadFile(dependency)
		if err != nil {
			return fmt.Errorf("read dependency %s: %w", dependency, err)
		}
		name := filepath.Base(dependency)
		key := name
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if previous, ok := written[key]; ok {
			if !bytes.Equal(previous, data) {
				return fmt.Errorf("dependencies with different contents share output name %q", name)
			}
			continue
		}
		written[key] = data
		target := filepath.Join(libDir, name)
		if SamePath(dependency, target) {
			continue
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return fmt.Errorf("write dependency %s: %w", target, err)
		}
	}
	Ok("Exported %d dependencies to %s", len(written), libDir)
	return nil
}
