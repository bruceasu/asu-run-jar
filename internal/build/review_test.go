package build

import (
	"archive/zip"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func requireJDK(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"javac", "java", "jar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s unavailable", tool)
		}
	}
}

func TestScriptCommentsAndTabDirectives(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "Helper.java"), "class Helper {}")
	source := filepath.Join(root, "Main.java")
	writeTestFile(t, source, "// It's an ordinary comment.\n//SOURCES\tHelper.java\n//COMPILE_OPTIONS\t-encoding UTF-8\nclass Main {}")
	d, err := ReadScriptDirectives(source)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Sources) != 1 || strings.Join(d.CompileOptions, " ") != "-encoding UTF-8" {
		t.Fatalf("incorrect directives: %+v", d)
	}
}

func TestCompileSourcePathWithSpaces(t *testing.T) {
	requireJDK(t)
	root := filepath.Join(t.TempDir(), "source files")
	source := filepath.Join(root, "Main.java")
	writeTestFile(t, source, "public class Main {}")
	if err := JavacCompile([]string{source}, root, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "Main.class")); err != nil {
		t.Fatal(err)
	}
}

func TestInferDefaultPackageInNestedFolder(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "nested", "Main.java")
	writeTestFile(t, source, "public class Main {}")
	got, err := InferMainFromSingle(root, source)
	if err != nil || got != "Main" {
		t.Fatalf("got %q, %v; want Main", got, err)
	}
}

func TestManifestClasspathRoundTrip(t *testing.T) {
	requireJDK(t)
	root := t.TempDir()
	classes := filepath.Join(root, "classes")
	if err := os.MkdirAll(classes, 0o755); err != nil {
		t.Fatal(err)
	}
	deps := []string{strings.Repeat("a", 45) + ".jar", "second dependency.jar", "third.jar"}
	jar := filepath.Join(root, "app.jar")
	if err := BuildJar(jar, classes, "Main", false, deps); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(jar)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	for _, f := range archive.File {
		if f.Name == "META-INF/MANIFEST.MF" {
			r, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(r)
			r.Close()
			if err != nil {
				t.Fatal(err)
			}
			unfolded := strings.ReplaceAll(string(data), "\r\n ", "")
			want := "Class-Path: lib/" + deps[0] + " lib/second%20dependency.jar lib/third.jar"
			if !strings.Contains(unfolded, want) {
				t.Fatalf("manifest lost dependency boundaries: %q", unfolded)
			}
			return
		}
	}
	t.Fatal("missing manifest")
}

func TestFatJarInvalidDependencyReturnsError(t *testing.T) {
	requireJDK(t)
	root := t.TempDir()
	classes := filepath.Join(root, "classes")
	if err := os.MkdirAll(classes, 0o755); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(root, "invalid.jar")
	writeTestFile(t, bad, "not a ZIP")
	defer func() {
		if p := recover(); p != nil {
			t.Errorf("packaging panicked instead of returning an error: %v", p)
		}
	}()
	if err := BuildJar(filepath.Join(root, "app.jar"), classes, "Main", true, []string{bad}); err == nil {
		t.Fatal("invalid dependency was accepted")
	}
}

func TestFatJarMergesServicesAndKeepsApplicationEntries(t *testing.T) {
	requireJDK(t)
	root := t.TempDir()
	classes := filepath.Join(root, "classes")
	service := "META-INF/services/example.Service"
	writeTestFile(t, filepath.Join(classes, filepath.FromSlash(service)), "example.Application\nexample.Shared\n")
	writeTestFile(t, filepath.Join(classes, "config.txt"), "application")
	dependency := filepath.Join(root, "dep.jar")
	f, err := os.Create(dependency)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range map[string]string{service: "example.Dependency\nexample.Shared # comment\n", "config.txt": "dependency", "META-INF/DEP.SF": "signature", "META-INF/DEP.RSA": "signature"} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	jar := filepath.Join(root, "app.jar")
	if err := BuildJar(jar, classes, "Main", true, []string{dependency}); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(jar)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	contents := map[string]string{}
	for _, entry := range archive.File {
		if _, duplicate := contents[entry.Name]; duplicate {
			t.Fatalf("duplicate entry: %s", entry.Name)
		}
		r, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		contents[entry.Name] = string(data)
	}
	if contents[service] != "example.Application\nexample.Shared\nexample.Dependency\n" {
		t.Fatalf("lost providers: %q", contents[service])
	}
	if contents["config.txt"] != "application" {
		t.Fatal("dependency replaced application resource")
	}
	if _, exists := contents["META-INF/DEP.SF"]; exists {
		t.Fatal("stale signature copied")
	}
	if _, exists := contents["META-INF/DEP.RSA"]; exists {
		t.Fatal("stale signature copied")
	}
	if _, exists := contents["META-INF/dependencies-static.lib"]; !exists {
		t.Fatal("missing static marker")
	}
}

func TestFatJarFailurePreservesExistingOutput(t *testing.T) {
	requireJDK(t)
	root := t.TempDir()
	jar := filepath.Join(root, "app.jar")
	writeTestFile(t, jar, "previous output")
	if err := BuildJar(jar, filepath.Join(root, "missing-classes"), "Main", true, nil); err == nil {
		t.Fatal("missing classes accepted")
	}
	data, err := os.ReadFile(jar)
	if err != nil || string(data) != "previous output" {
		t.Fatalf("previous output lost: %q, %v", data, err)
	}
}

func TestCopyExplibReportsFailures(t *testing.T) {
	root := t.TempDir()
	if err := CopyExplib(root, []string{filepath.Join(root, "missing.jar")}); err == nil {
		t.Fatal("missing dependency accepted")
	}
	a, b := filepath.Join(root, "a", "dep.jar"), filepath.Join(root, "b", "dep.jar")
	writeTestFile(t, a, "a")
	writeTestFile(t, b, "b")
	if err := CopyExplib(root, []string{a, b}); err == nil {
		t.Fatal("conflicting dependency names accepted")
	}
}

func TestMavenJarOutputBesideDependencySource(t *testing.T) {
	requireJDK(t)
	root := t.TempDir()
	t.Chdir(root)
	writeTestFile(t, filepath.Join("target", "classes", "config.txt"), "config")
	dependency := filepath.Join("target", "lib", "dep.jar")
	writeTestFile(t, dependency, "dependency contents")
	if err := BuildMavenJar(filepath.Join("target", "app.jar"), "Main", false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dependency)
	if err != nil || string(data) != "dependency contents" {
		t.Fatalf("dependency deleted: %q, %v", data, err)
	}
}

func TestMavenWrapperUsesExplicitPath(t *testing.T) {
	t.Chdir(t.TempDir())
	name := "mvnw"
	if os.PathSeparator == '\\' {
		name += ".cmd"
	}
	writeTestFile(t, name, "")
	command := FindMavenCommand()
	if command != "./mvnw" && command != ".\\mvnw.cmd" {
		t.Fatalf("wrapper must have explicit path, got %q", command)
	}
}
