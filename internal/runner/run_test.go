package runner

import (
	"archive/zip"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bruceasu/asu-run-jar/internal/build"
)

func TestJShellRunsScriptWithDefaultImportsAndExits(t *testing.T) {
	jshell, err := exec.LookPath("jshell")
	if err != nil {
		t.Skip("jshell unavailable")
	}
	home, ok := jdkHomeForExecutable(jshell)
	if !ok {
		t.Skip("jshell is not in a JDK bin directory")
	}
	root := t.TempDir()
	script := filepath.Join(root, "script.jsh")
	if err := os.WriteFile(script, []byte("System.out.println(List.of(args[0]).get(0));\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestJShellChildProcess$")
	cmd.Env = append(os.Environ(), "AJAVA_TEST_JSHELL_SCRIPT="+script, "AJAVA_TEST_JSHELL_HOME="+home)
	cmd.Stdin = strings.NewReader("System.out.println(\"UNEXPECTED_INTERACTIVE_INPUT\");\n/exit\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("JShell run: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "SCRIPT_COMPLETED") || strings.Contains(string(out), "UNEXPECTED_INTERACTIVE_INPUT") {
		t.Fatalf("script did not run and exit correctly:\n%s", out)
	}
}

func TestJShellChildProcess(t *testing.T) {
	script := os.Getenv("AJAVA_TEST_JSHELL_SCRIPT")
	if script == "" {
		return
	}
	if err := RunJShell(script, []string{"SCRIPT_COMPLETED"}, false, os.Getenv("AJAVA_TEST_JSHELL_HOME")); err != nil {
		t.Fatal(err)
	}
}

func TestReadMainClassContinuationAndSections(t *testing.T) {
	for _, tc := range []struct{ manifest, want string }{
		{"Manifest-Version: 1.0\r\nMain-Class: com.example.Long\r\n Name\r\n\r\nName: other\r\nMain-Class: Wrong\r\n", "com.example.LongName"},
		{"Manifest-Version: 1.0\r\n\r\nName: other\r\nMain-Class: Wrong\r\n", ""},
	} {
		path := filepath.Join(t.TempDir(), "app.jar")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		w, err := zw.Create("META-INF/MANIFEST.MF")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(tc.manifest)); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		f.Close()
		r, err := zip.OpenReader(path)
		if err != nil {
			t.Fatal(err)
		}
		got, _, err := build.ReadManifest(r.File[0])
		r.Close()
		if err != nil || got != tc.want {
			t.Fatalf("got %q, %v; want %q", got, err, tc.want)
		}
	}
}

func TestRelativeJDKExecutableResolvesAbsoluteHome(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	bin := filepath.Join("jdk", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(bin, executableName("java"))
	if err := os.WriteFile(path, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := resolveJDKHome(path)
	if err != nil || !filepath.IsAbs(got) || got != filepath.Join(root, "jdk") {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestJavaDryRunDoesNotStageFiles(t *testing.T) {
	if _, err := exec.LookPath("javac"); err != nil {
		t.Skip("javac unavailable")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "Main.java")
	if err := os.WriteFile(source, []byte("//FILES copy.txt=Main.java\nclass Main {}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RunJava(source, nil, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "copy.txt")); !os.IsNotExist(err) {
		t.Fatalf("dry-run staged a file, stat error %v", err)
	}
}

func TestJavaVersionIgnoresToolOptionNumbers(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java unavailable")
	}
	t.Setenv("JAVA_TOOL_OPTIONS", "")
	want, err := javaMajorVersion(java)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("JAVA_TOOL_OPTIONS", "-Xmx256m")
	if got, err := javaMajorVersion(java); err != nil || got != want {
		t.Fatalf("got Java %d, %v, want %d", got, err, want)
	}
}

func TestBootstrapArgumentsAreValidJava(t *testing.T) {
	if _, err := exec.LookPath("javac"); err != nil {
		t.Skip("javac unavailable")
	}
	root := t.TempDir()
	bootstrap := filepath.Join(root, "bootstrap.jsh")
	args := []string{"\x00\x01\a\v", "quote\" slash\\ newline\n", "日本語😀"}
	if err := makeJShellBootstrap(bootstrap, args); err != nil {
		t.Fatal(err)
	}
	declaration, err := os.ReadFile(bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	source := "public class Bootstrap { public static void main(String[] unused) {" + string(declaration) + "for (String arg : args) { for (int i = 0; i < arg.length(); i++) System.out.print(Integer.toHexString(arg.charAt(i)) + \",\"); System.out.println(); } }}"
	path := filepath.Join(root, "Bootstrap.java")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("javac", "-encoding", "UTF-8", path).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v\n%s", err, out)
	}
	out, err := exec.Command("java", "-cp", root, "Bootstrap").CombinedOutput()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "0,1,7,b,") || !strings.Contains(string(out), "65e5,672c,8a9e,d83d,de00,") {
		t.Fatalf("arguments changed: %s", out)
	}
}
