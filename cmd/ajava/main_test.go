package main

import (
	"archive/zip"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestBuildExistingJar(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("bad.jar", []byte("incomplete"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"missing.jar", ".", "bad.jar"} {
		if run([]string{"build", "-jar", path}) == 0 {
			t.Errorf("accepted invalid JAR %q", path)
		}
	}
	f, err := os.Create("app.jar")
	if err != nil {
		t.Fatal(err)
	}
	if err := zip.NewWriter(f).Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if run([]string{"build", "-jar", "app.jar"}) != 0 {
		t.Fatal("valid JAR rejected")
	}
}

func TestIDEKeepsUserFiles(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PATH", "")
	for _, tc := range []struct{ kind, path string }{
		{"vsc", "src/Main.java"}, {"vsc", ".vscode/settings.json"},
		{"eclipse", ".classpath"}, {"idea", ".idea/misc.xml"},
	} {
		if run([]string{"ide", tc.kind}) != 0 {
			t.Fatalf("generate %s", tc.kind)
		}
		if _, err := os.Stat(tc.path); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tc.path, []byte("edited"), 0o600); err != nil {
			t.Fatal(err)
		}
		if run([]string{"ide", tc.kind}) != 0 {
			t.Fatalf("regenerate %s", tc.kind)
		}
		if b, err := os.ReadFile(tc.path); err != nil || string(b) != "edited" {
			t.Errorf("%s overwritten, error %v", tc.path, err)
		}
	}
	module, err := os.ReadFile(".idea/JavaProject.iml")
	if err != nil || !strings.Contains(string(module), "file://$PROJECT_DIR$/src") {
		t.Fatalf("incorrect IDEA source folder, error %v", err)
	}
}

func TestIDELeavesGitIndexAlone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	t.Chdir(t.TempDir())
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"} {
		if value, ok := os.LookupEnv(key); ok {
			t.Setenv(key, value)
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	if out, err := exec.Command("git", "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if run([]string{"ide", "vsc", "app"}) != 0 {
		t.Fatal("IDE generation failed")
	}
	if out, err := exec.Command("git", "ls-files", "--cached").Output(); err != nil || len(out) > 0 {
		t.Fatalf("unexpected index: %s, %v", out, err)
	}
}
