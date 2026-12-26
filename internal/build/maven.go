package build

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// ResolveMavenDependency 解析 Maven 依赖：groupId:artifactId:version -> 本地路径或下载
func ResolveMavenDependency(coordinate string) (string, error) {
	parts := strings.Split(coordinate, ":")
	if len(parts) != 3 {
		return "", fmt.Errorf("invalid Maven coordinate format: %s (expected groupId:artifactId:version)", coordinate)
	}

	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, `/\?#`) {
			return "", fmt.Errorf("invalid Maven coordinate: %s", coordinate)
		}
	}
	groupId := parts[0]
	artifactId := parts[1]
	version := parts[2]

	// 构建本地 Maven 仓库路径
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to get user home directory: %w", err)
	}

	groupPath := strings.ReplaceAll(groupId, ".", string(filepath.Separator))
	localPath := filepath.Join(home, ".m2", "repository", groupPath, artifactId, version,
		fmt.Sprintf("%s-%s.jar", artifactId, version))

	// 检查本地文件是否存在
	if _, err := os.Stat(localPath); err == nil {
		if err := ValidateJar(localPath); err != nil {
			return "", fmt.Errorf("invalid cached JAR %s: %w", localPath, err)
		}
		Info("[MAVEN] Found locally: %s", coordinate)
		return localPath, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}

	// 本地不存在，尝试从 Maven 中央仓库下载
	Info("[MAVEN] Downloading: %s", coordinate)
	if err := DownloadMavenArtifact(groupId, artifactId, version, localPath); err != nil {
		return "", fmt.Errorf("failed to download: %w", err)
	}

	Ok("[MAVEN] Downloaded: %s -> %s", coordinate, localPath)
	return localPath, nil
}

// DownloadMavenArtifact 从 Maven 中央仓库下载 JAR 文件
func DownloadMavenArtifact(groupId, artifactId, version, destPath string) error {
	// Maven 中央仓库 URL
	groupPath := strings.ReplaceAll(groupId, ".", "/")
	jarFileName := fmt.Sprintf("%s-%s.jar", artifactId, version)
	url := fmt.Sprintf("https://repo1.maven.org/maven2/%s/%s/%s/%s",
		groupPath, artifactId, version, jarFileName)

	return downloadJar(url, destPath)
}

func downloadJar(url, destPath string) error {
	client := http.Client{Timeout: 2 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return fmt.Errorf("download JAR: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download JAR: HTTP %s", resp.Status)
	}
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := stageFile(dir, resp.Body)
	if err != nil {
		return fmt.Errorf("download JAR body: %w", err)
	}
	defer os.Remove(tmp)
	if err := ValidateJar(tmp); err != nil {
		return fmt.Errorf("invalid downloaded JAR: %w", err)
	}
	return os.Rename(tmp, destPath)
}

// DetectMavenProject 检测是否为 Maven 项目
func DetectMavenProject() bool {
	// 检查 pom.xml 是否存在
	if _, err := os.Stat("pom.xml"); err == nil {
		return true
	}
	return false
}

// FindMavenCommand prefers the wrapper in the current project.
func FindMavenCommand() string {
	return MavenCommandIn(".")
}

func MavenCommandIn(dir string) string {
	name := "mvnw"
	if runtime.GOOS == "windows" {
		name = "mvnw.cmd"
	}
	path := filepath.Join(dir, name)
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		if filepath.Dir(path) == "." {
			return "." + string(filepath.Separator) + name
		}
		return path
	}
	return "mvn"
}

// MavenCompile Maven 编译
func MavenCompile() error {
	mvnCmd := FindMavenCommand()
	Info("[MAVEN] Compiling with: %s clean compile -DskipTests", mvnCmd)

	cmd := exec.Command(mvnCmd, "clean", "compile", "-DskipTests")
	outb, errb, err := Run(cmd)
	if err != nil {
		return fmt.Errorf("Maven compile failed: %v\n%s\n%s", err, outb, errb)
	}
	return nil
}

// ExtractMainClassFromPom 从 pom.xml 提取主类
func ExtractMainClassFromPom() (string, error) {
	data, err := os.ReadFile("pom.xml")
	if err != nil {
		return "", err
	}
	type pomProperty struct {
		XMLName xml.Name
		Value   string `xml:",chardata"`
	}
	type pluginConfig struct {
		MainClass string `xml:"mainClass"`
		Archive   struct {
			Manifest struct {
				MainClass string `xml:"mainClass"`
			} `xml:"manifest"`
		} `xml:"archive"`
	}
	type pomPlugin struct {
		GroupID       string       `xml:"groupId"`
		ArtifactID    string       `xml:"artifactId"`
		Configuration pluginConfig `xml:"configuration"`
	}
	var pom struct {
		GroupID  string `xml:"groupId"`
		Artifact string `xml:"artifactId"`
		Version  string `xml:"version"`
		Parent   struct {
			GroupID string `xml:"groupId"`
			Version string `xml:"version"`
		} `xml:"parent"`
		Properties struct {
			Values []pomProperty `xml:",any"`
		} `xml:"properties"`
		Build struct {
			Plugins []pomPlugin `xml:"plugins>plugin"`
		} `xml:"build"`
	}
	if err := xml.Unmarshal(data, &pom); err != nil {
		return "", fmt.Errorf("parse pom.xml: %w", err)
	}
	groupID := pom.GroupID
	if groupID == "" {
		groupID = pom.Parent.GroupID
	}
	properties := map[string]string{
		"project.groupId":        groupID,
		"groupId":                groupID,
		"project.artifactId":     pom.Artifact,
		"artifactId":             pom.Artifact,
		"project.version":        pom.Version,
		"version":                pom.Version,
		"project.parent.version": pom.Parent.Version,
	}
	for _, property := range pom.Properties.Values {
		properties[property.XMLName.Local] = strings.TrimSpace(property.Value)
	}
	mainClass := properties["start-class"]
	if mainClass == "" {
		mainClass = properties["mainClass"]
	}
	if mainClass == "" {
		for _, plugin := range pom.Build.Plugins {
			value := strings.TrimSpace(plugin.Configuration.MainClass)
			if value == "" {
				value = strings.TrimSpace(plugin.Configuration.Archive.Manifest.MainClass)
			}
			if value == "" {
				continue
			}
			if plugin.ArtifactID == "spring-boot-maven-plugin" {
				mainClass = value
				break
			}
			if mainClass == "" {
				mainClass = value
			}
		}
	}
	if mainClass == "" {
		return "", nil
	}
	propertyRef := regexp.MustCompile(`\$\{([^}]+)\}`)
	for range 10 {
		if !propertyRef.MatchString(mainClass) {
			return strings.TrimSpace(mainClass), nil
		}
		previous := mainClass
		mainClass = propertyRef.ReplaceAllStringFunc(mainClass, func(reference string) string {
			if value, ok := properties[reference[2:len(reference)-1]]; ok {
				return value
			}
			return reference
		})
		if mainClass == previous {
			break
		}
	}
	return "", fmt.Errorf("main class contains unresolved Maven properties: %s", mainClass)
}

// BuildMavenJar packages the compiled project and its current runtime dependencies.
func BuildMavenJar(jarPath, mainClass string, staticMode bool) error {
	deps, err := collectJars(filepath.Join("target", "lib"))
	if err != nil {
		return err
	}
	if err := BuildJar(jarPath, filepath.Join("target", "classes"), mainClass, staticMode, deps); err != nil {
		return err
	}
	if staticMode {
		return nil
	}
	return CopyExplib(filepath.Dir(jarPath), deps)
}

// BuildMavenProject 处理 Maven 项目的完整构建流程
func BuildMavenProject(
	mainFQCN, outDir, jarName string,
	skipJar, staticMode bool,
) (jarPath, mainClass string, err error) {
	// Maven 项目构建流程
	Info("[MAVEN] Detected Maven project")

	// 使用 Maven 编译
	if err := MavenCompile(); err != nil {
		return "", "", err
	}
	Ok("[MAVEN] Compiled successfully")

	// 推断主类
	mainClass = strings.TrimSpace(mainFQCN)
	if mainClass == "" && !skipJar {
		mainClass, err = ExtractMainClassFromPom()
		if err != nil {
			return "", "", fmt.Errorf("read Maven main class: %w", err)
		}
		if mainClass != "" {
			Info("[MAVEN] Found main class from pom.xml: %s", mainClass)
		}
	}

	if mainClass == "" && !skipJar {
		Info("[HINT] Main class not specified. Set -main com.example.Main if you want a runnable JAR.")
	}

	// 确保输出目录存在
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", "", fmt.Errorf("create out dir: %w", err)
	}

	// 处理依赖和打包
	if !skipJar && mainClass != "" {
		jarPath = filepath.Join(outDir, jarName)

		if err := MavenCopyDependenciesTo(filepath.Join("target", "lib")); err != nil {
			return "", "", err
		}
		if err := BuildMavenJar(jarPath, mainClass, staticMode); err != nil {
			return "", "", err
		}
		Ok("[MAVEN] Built JAR: %s", jarPath)
		Info(`[RUN] java -jar "%s"`, jarPath)
	}

	return jarPath, mainClass, nil
}
