package build

import (
	"bufio"
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ScriptFile maps a source file to its path in the script's runtime directory
// or generated JAR.
type ScriptFile struct {
	Target string
	Source string
}

// ScriptDirectives contains the local source and resource declarations used
// by an ajava script. Maven dependencies are parsed separately so existing
// dep.lib behavior remains unchanged for project builds.
type ScriptDirectives struct {
	JDK            string
	Sources        []string
	Files          []ScriptFile
	CompileOptions []string
	RuntimeOptions []string
}

// ReadScriptDirectives reads //SOURCES, //FILES, //COMPILE_OPTIONS, and
// //RUNTIME_OPTIONS from a source file. Local paths are relative to the file.
func ReadScriptDirectives(source string) (ScriptDirectives, error) {
	absSource, err := filepath.Abs(source)
	if err != nil {
		return ScriptDirectives{}, fmt.Errorf("resolve script path: %w", err)
	}
	file, err := os.Open(absSource)
	if err != nil {
		return ScriptDirectives{}, fmt.Errorf("open Java source %s: %w", source, err)
	}
	defer file.Close()

	var result ScriptDirectives
	scanner := bufio.NewScanner(file)
	for lineNo := 1; scanner.Scan(); lineNo++ {
		line := strings.TrimSpace(scanner.Text())
		name, value, ok := directiveLine(line)
		if !ok {
			continue
		}
		switch name {
		case "SOURCES", "FILES", "COMPILE_OPTIONS", "RUNTIME_OPTIONS", "JDK":
		default:
			continue
		}
		var tokens []string
		if name == "SOURCES" {
			tokens, err = splitReferenceTokens(value)
		} else {
			tokens, err = splitDependencyTokens(value)
		}
		if err != nil {
			return ScriptDirectives{}, fmt.Errorf("%s:%d: %w", source, lineNo, err)
		}
		if (name == "SOURCES" || name == "FILES") && len(tokens) == 0 {
			return ScriptDirectives{}, fmt.Errorf("%s:%d: //%s requires at least one path", source, lineNo, name)
		}
		switch name {
		case "SOURCES":
			for _, token := range tokens {
				paths, err := expandSourceReference(filepath.Dir(absSource), token)
				if err != nil {
					return ScriptDirectives{}, fmt.Errorf("%s:%d: %w", source, lineNo, err)
				}
				result.Sources = append(result.Sources, paths...)
			}
		case "FILES":
			for _, token := range tokens {
				files, err := expandScriptFile(filepath.Dir(absSource), token)
				if err != nil {
					return ScriptDirectives{}, fmt.Errorf("%s:%d: %w", source, lineNo, err)
				}
				result.Files = append(result.Files, files...)
			}
		case "COMPILE_OPTIONS":
			result.CompileOptions = append(result.CompileOptions, tokens...)
		case "RUNTIME_OPTIONS":
			result.RuntimeOptions = append(result.RuntimeOptions, tokens...)
		case "JDK":
			if len(tokens) != 1 {
				return ScriptDirectives{}, fmt.Errorf("%s:%d: //JDK requires one version or JDK home path", source, lineNo)
			}
			if result.JDK != "" && result.JDK != tokens[0] {
				return ScriptDirectives{}, fmt.Errorf("%s:%d: conflicting //JDK directives", source, lineNo)
			}
			result.JDK = tokens[0]
		}
	}
	if err := scanner.Err(); err != nil {
		return ScriptDirectives{}, fmt.Errorf("read Java source %s: %w", source, err)
	}
	result.Sources = uniquePaths(result.Sources)
	return result, nil
}

func directiveLine(line string) (name, value string, ok bool) {
	if !strings.HasPrefix(line, "//") {
		return "", "", false
	}
	line = strings.TrimPrefix(line, "//")
	name = line
	if i := strings.IndexAny(line, " \t"); i >= 0 {
		name, value = line[:i], line[i+1:]
	}
	return strings.ToUpper(strings.TrimSpace(name)), strings.TrimSpace(value), true
}

func expandSourceReference(baseDir, reference string) ([]string, error) {
	matches, err := globDirectiveReference(baseDir, reference)
	if err != nil {
		return nil, fmt.Errorf("invalid source pattern %q: %w", reference, err)
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("source not found: %s", reference)
	}
	var sources []string
	for _, match := range matches {
		info, err := os.Stat(match)
		if err != nil {
			return nil, fmt.Errorf("inspect source %s: %w", match, err)
		}
		if info.IsDir() {
			err = filepath.WalkDir(match, func(path string, entry fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if !entry.IsDir() && strings.EqualFold(filepath.Ext(path), ".java") {
					sources = append(sources, path)
				}
				return nil
			})
			if err != nil {
				return nil, fmt.Errorf("scan source directory %s: %w", match, err)
			}
			continue
		}
		if !strings.EqualFold(filepath.Ext(match), ".java") {
			return nil, fmt.Errorf("source is not a .java file or directory: %s", match)
		}
		sources = append(sources, match)
	}
	if len(sources) == 0 {
		return nil, fmt.Errorf("source reference contains no .java files: %s", reference)
	}
	return uniquePaths(sources), nil
}

func expandScriptFile(baseDir, token string) ([]ScriptFile, error) {
	target, source := token, token
	mapped := false
	if left, right, ok := strings.Cut(token, "="); ok {
		target, source = left, right
		mapped = true
		if target == "" || source == "" {
			return nil, fmt.Errorf("invalid //FILES mapping %q; use target=source", token)
		}
	}
	if !filepath.IsAbs(source) {
		source = filepath.Join(baseDir, source)
	}
	matches, err := filepath.Glob(source)
	if err != nil {
		return nil, fmt.Errorf("invalid file pattern %q: %w", token, err)
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("file not found: %s", token)
	}

	var result []ScriptFile
	for _, match := range matches {
		info, err := os.Stat(match)
		if err != nil {
			return nil, fmt.Errorf("inspect file %s: %w", match, err)
		}
		matchTarget := target
		if !mapped {
			matchTarget, err = filepath.Rel(baseDir, match)
			if err != nil || strings.HasPrefix(matchTarget, ".."+string(filepath.Separator)) {
				matchTarget = filepath.Base(match)
			}
			matchTarget = filepath.ToSlash(filepath.Clean(matchTarget))
		}
		if info.IsDir() {
			err = filepath.WalkDir(match, func(path string, entry fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if entry.IsDir() {
					return nil
				}
				rel, err := filepath.Rel(match, path)
				if err != nil {
					return err
				}
				dest := filepath.ToSlash(filepath.Join(matchTarget, rel))
				if err := validateScriptTarget(dest); err != nil {
					return err
				}
				result = append(result, ScriptFile{Target: dest, Source: path})
				return nil
			})
			if err != nil {
				return nil, fmt.Errorf("scan resource directory %s: %w", match, err)
			}
			continue
		}
		if err := validateScriptTarget(matchTarget); err != nil {
			return nil, err
		}
		result = append(result, ScriptFile{Target: filepath.ToSlash(filepath.Clean(matchTarget)), Source: match})
	}
	return result, nil
}

func validateScriptTarget(target string) error {
	clean := filepath.Clean(filepath.FromSlash(target))
	if !filepath.IsLocal(clean) || clean == "." {
		return fmt.Errorf("//FILES target must stay inside the output: %s", target)
	}
	return nil
}

// ResolveScript follows //SOURCES recursively, keeping the entry file first.
// Only that file controls runtime options, compiler options and staged files.
func ResolveScript(mainSource string) (ScriptDirectives, error) {
	return resolveSources([]string{mainSource}, false)
}

func resolveSources(roots []string, project bool) (ScriptDirectives, error) {
	var result ScriptDirectives
	queue := append([]string(nil), roots...)
	seen := make(map[string]bool)
	for i := 0; i < len(queue); i++ {
		source, err := filepath.Abs(queue[i])
		if err != nil {
			return ScriptDirectives{}, fmt.Errorf("resolve source: %w", err)
		}
		key := pathKey(source)
		if seen[key] {
			continue
		}
		seen[key] = true
		d, err := ReadScriptDirectives(source)
		if err != nil {
			return ScriptDirectives{}, err
		}
		queue = append(queue, d.Sources...)
		result.Sources = append(result.Sources, source)
		if i == 0 {
			result.JDK, result.RuntimeOptions = d.JDK, d.RuntimeOptions
		}
		if project || i == 0 {
			result.Files = append(result.Files, d.Files...)
			result.CompileOptions = append(result.CompileOptions, d.CompileOptions...)
		}
	}
	if project {
		sort.Strings(result.Sources)
	}
	return result, nil
}

// CopyScriptFiles stages declared resources under destination. Target paths
// are validated during parsing and checked again before writing.
func CopyScriptFiles(destination string, files []ScriptFile) error {
	seen := map[string]string{}
	for _, file := range files {
		if err := validateScriptTarget(file.Target); err != nil {
			return err
		}
		target := filepath.Join(destination, filepath.FromSlash(file.Target))
		key := pathKey(target)
		if previous, ok := seen[key]; ok {
			if filepath.Clean(previous) == filepath.Clean(file.Source) {
				continue
			}
			return fmt.Errorf("duplicate //FILES target: %s", file.Target)
		}
		seen[key] = file.Source
		data, err := os.ReadFile(file.Source)
		if err != nil {
			return fmt.Errorf("read resource %s: %w", file.Source, err)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("create resource directory: %w", err)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return fmt.Errorf("write resource %s: %w", target, err)
		}
	}
	return nil
}

// StageScriptFiles places declared resources in a script's execution
// directory. Existing files are never overwritten.
func StageScriptFiles(destination string, files []ScriptFile) error {
	root, err := filepath.Abs(destination)
	if err != nil {
		return fmt.Errorf("resolve script execution directory: %w", err)
	}
	for _, file := range files {
		if err := validateScriptTarget(file.Target); err != nil {
			return err
		}
		target := filepath.Join(root, filepath.FromSlash(file.Target))
		if SamePath(target, file.Source) {
			continue
		}
		data, err := os.ReadFile(file.Source)
		if err != nil {
			return fmt.Errorf("read resource %s: %w", file.Source, err)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("create resource directory: %w", err)
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if os.IsExist(err) {
			existing, readErr := os.ReadFile(target)
			if readErr != nil {
				return fmt.Errorf("read existing resource %s: %w", target, readErr)
			}
			if bytes.Equal(existing, data) {
				continue
			}
			return fmt.Errorf("//FILES target already exists with different content: %s", target)
		}
		if err != nil {
			return fmt.Errorf("create resource %s: %w", target, err)
		}
		_, err = out.Write(data)
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(target)
			return fmt.Errorf("stage resource %s: %w", target, err)
		}
	}
	return nil
}

func uniquePaths(paths []string) []string {
	seen := make(map[string]bool, len(paths))
	result := make([]string, 0, len(paths))
	for _, path := range paths {
		abs, err := filepath.Abs(path)
		if err == nil {
			path = abs
		}
		key := filepath.Clean(path)
		if !seen[key] {
			seen[key] = true
			result = append(result, key)
		}
	}
	sort.Strings(result)
	return result
}
