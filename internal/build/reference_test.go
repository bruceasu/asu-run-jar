package build

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDirectiveSearchPath(t *testing.T) {
	root := t.TempDir()
	local := filepath.Join(root, "local")
	first := filepath.Join(root, "first path")
	second := filepath.Join(root, "second")
	t.Setenv("JAVA_SRC_PATH", strings.Join([]string{first, second}, string(os.PathListSeparator)))
	for _, dir := range []string{local, first, second} {
		writeTestFile(t, filepath.Join(dir, "Helper.java"), "class Helper {}")
		writeTestFile(t, filepath.Join(dir, "lib.jar"), "jar")
	}
	writeTestFile(t, filepath.Join(second, "Nested.java"), "//DEPS <lib.jar>\nclass Nested {}")
	main := filepath.Join(local, "Main.java")
	writeTestFile(t, main, "//SOURCES \"Helper.java\" <Nested.java> <Helper.java>\n//DEPS \"lib.jar\" <lib.jar>\nclass Main {}")

	script, err := ResolveScript(main)
	if err != nil {
		t.Fatal(err)
	}
	sources := script.Sources
	wantSources := []string{main, filepath.Join(first, "Helper.java"), filepath.Join(local, "Helper.java"), filepath.Join(second, "Nested.java")}
	if !reflect.DeepEqual(sources, wantSources) {
		t.Fatalf("sources = %v, want %v", sources, wantSources)
	}
	deps, err := CollectJavaDependencyDeclarations(sources)
	if err != nil {
		t.Fatal(err)
	}
	wantJars := []string{filepath.Join(local, "lib.jar"), filepath.Join(first, "lib.jar")}
	if !reflect.DeepEqual(deps.Jars, wantJars) {
		t.Fatalf("JARs = %v, want %v", deps.Jars, wantJars)
	}
}

func TestDirectiveSearchPathMissingAndGlobs(t *testing.T) {
	root := t.TempDir()
	local := filepath.Join(root, "local")
	search := filepath.Join(root, "search path")
	t.Setenv("JAVA_SRC_PATH", search)
	writeTestFile(t, filepath.Join(local, "only.java"), "class Only {}")
	writeTestFile(t, filepath.Join(search, "with space.java"), "class Space {}")
	writeTestFile(t, filepath.Join(search, "libs", "one.jar"), "jar")
	main := filepath.Join(local, "Main.java")
	writeTestFile(t, main, "//SOURCES \"with space.java\"\n//DEPS libs/*.jar\nclass Main {}")
	if _, err := ResolveScript(main); err != nil {
		t.Fatal(err)
	}
	if _, err := CollectJavaDependencyDeclarations([]string{main}); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, main, "//SOURCES <only.java>\nclass Main {}")
	if _, err := ResolveScript(main); err == nil || !strings.Contains(err.Error(), "source not found") {
		t.Fatalf("expected missing source error, got %v", err)
	}
	writeTestFile(t, main, "//DEPS <missing.jar>\nclass Main {}")
	if _, err := CollectJavaDependencyDeclarations([]string{main}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected missing dependency error, got %v", err)
	}
}

func TestAbsoluteDirectiveReferences(t *testing.T) {
	root := t.TempDir()
	local := filepath.Join(root, "local")
	t.Setenv("JAVA_SRC_PATH", filepath.Join(root, "unused"))
	javaFile := filepath.Join(root, "absolute source.java")
	jarFile := filepath.Join(root, "absolute dependency.jar")
	writeTestFile(t, javaFile, "class Helper {}")
	writeTestFile(t, jarFile, "jar")
	main := filepath.Join(local, "Main.java")
	writeTestFile(t, main, "//SOURCES <"+javaFile+">\n//DEPS <"+jarFile+">\nclass Main {}")
	directives, err := ReadScriptDirectives(main)
	if err != nil || !reflect.DeepEqual(directives.Sources, []string{javaFile}) {
		t.Fatalf("sources = %v, error = %v", directives.Sources, err)
	}
	deps, err := CollectJavaDependencyDeclarations([]string{main})
	if err != nil || !reflect.DeepEqual(deps.Jars, []string{jarFile}) {
		t.Fatalf("JARs = %v, error = %v", deps.Jars, err)
	}
}
