package build

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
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
	if _, err := os.Stat(filepath.Join(root, "lib", "dep.jar")); !os.IsNotExist(err) {
		t.Fatal("conflict left a partial export")
	}
	writeTestFile(t, b, "a")
	if err := CopyExplib(root, []string{a, b}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "lib", "dep.jar")); err != nil || string(data) != "a" {
		t.Fatal("identical dependencies were not exported")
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

func TestDownloadJarPublishesOnlyCompleteArchives(t *testing.T) {
	var jar bytes.Buffer
	if err := zip.NewWriter(&jar).Close(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/truncated":
			w.Header().Set("Content-Length", "1000")
			w.Write(jar.Bytes())
		case "/invalid":
			io.WriteString(w, "invalid JAR")
		case "/missing":
			http.NotFound(w, r)
		default:
			w.Write(jar.Bytes())
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	target := filepath.Join(dir, "dep.jar")
	writeTestFile(t, target, "previous")
	for _, path := range []string{"/truncated", "/invalid", "/missing"} {
		if err := downloadJar(server.URL+path, target); err == nil {
			t.Errorf("accepted %s", path)
		}
		if data, err := os.ReadFile(target); err != nil || string(data) != "previous" {
			t.Fatalf("%s changed existing artifact", path)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
			t.Fatalf("%s left temporary files: %v, %v", path, entries, err)
		}
	}
	if err := downloadJar(server.URL+"/valid", target); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(target); err != nil || !bytes.Equal(data, jar.Bytes()) {
		t.Fatal("downloaded JAR does not match")
	}
}

func TestMavenMainClassProperties(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, tc := range []struct{ value, want string }{
		{"${package}.App", "org.example.App"}, {"${unknown}", ""}, {"${mainClass}", ""},
	} {
		writeTestFile(t, "pom.xml", "<project><groupId>org.example</groupId><properties>"+
			"<package>${project.groupId}</package><mainClass>"+tc.value+"</mainClass></properties></project>")
		got, err := ExtractMainClassFromPom()
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("mainClass %s: got %q, %v", tc.value, got, err)
		}
	}
}

func TestRebuildExcludesRemovedClassesAndResources(t *testing.T) {
	requireJDK(t)
	t.Chdir(t.TempDir())
	writeTestFile(t, "src/old.txt", "resource")
	writeTestFile(t, "classes/keep.txt", "user file")
	for _, fat := range []bool{false, true} {
		writeTestFile(t, "src/Main.java", "//FILES old.txt\nclass Main { static class Old {} }")
		if _, _, err := BuildJavaProject("src", "out", "app.jar", "", false, fat, false); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, "src/Main.java", "class Main {}")
		jar, _, err := BuildJavaProject("src", "out", "app.jar", "", false, fat, false)
		if err != nil {
			t.Fatal(err)
		}
		z, err := zip.OpenReader(jar)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range z.File {
			switch file.Name {
			case "Main$Old.class", "old.txt", "keep.txt":
				t.Errorf("fat=%v: stale JAR entry %s", fat, file.Name)
			}
		}
		z.Close()
	}
	if b, err := os.ReadFile("classes/keep.txt"); err != nil || string(b) != "user file" {
		t.Fatal("existing classes directory modified")
	}
}

func TestStageScriptFilesRepeatAndConflict(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "dev.txt")
	target := filepath.Join(root, "config.txt")
	writeTestFile(t, source, "original")
	files := []ScriptFile{{Source: source, Target: "config.txt"}}
	for range 2 {
		if err := StageScriptFiles(root, files); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, target, "edited")
	if err := StageScriptFiles(root, files); err == nil {
		t.Fatal("expected a resource conflict")
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "edited" {
		t.Fatal("resource overwritten")
	}
}

func TestRuntimeProtectsExistingOutput(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "runtime")
	keep := filepath.Join(existing, "keep.txt")
	writeTestFile(t, keep, "original")
	err := BuildRuntimeAppImage("app.jar", dir, "app", "", existing, "", "", "", false)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected output conflict, got %v", err)
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "original" {
		t.Fatal("existing runtime contents changed")
	}
}

func TestRuntimeInputIncludesOnlyDeclaredJars(t *testing.T) {
	dir := t.TempDir()
	jar := filepath.Join(dir, "app.jar")
	writeTestFile(t, filepath.Join(dir, "unrelated.txt"), "private")
	writeTestFile(t, filepath.Join(dir, "lib", "old.jar"), "old")
	writeTestFile(t, filepath.Join(dir, "lib", "my dep.jar"), "current")
	var data bytes.Buffer
	zw := zip.NewWriter(&data)
	mf, err := zw.Create("META-INF/MANIFEST.MF")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(mf, "Main-Class: my.\r\n Main\r\nClass-Path: lib/my%20\r\n dep.jar\r\n\r\nName: other\r\nMain-Class: Wrong\r\n"); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jar, data.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "input")
	main, jars, err := prepareRuntimeInput(jar, input)
	if err != nil || main != "my.Main" || len(jars) != 1 {
		t.Fatalf("main=%q, dependencies=%v, err=%v", main, jars, err)
	}
	if b, err := os.ReadFile(filepath.Join(input, "lib", "my dep.jar")); err != nil || string(b) != "current" {
		t.Fatal("missing runtime dependency")
	}
	for _, name := range []string{"unrelated.txt", "lib/old.jar"} {
		if _, err := os.Stat(filepath.Join(input, name)); !os.IsNotExist(err) {
			t.Errorf("unexpected input %s, stat error %v", name, err)
		}
	}
}
