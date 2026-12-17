package build

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func globDirectiveReference(baseDir, reference string) ([]string, error) {
	searchOnly := strings.HasPrefix(reference, "<") && strings.HasSuffix(reference, ">")
	if searchOnly {
		reference = reference[1 : len(reference)-1]
		if reference == "" || (!filepath.IsAbs(reference) && filepath.VolumeName(reference) != "") {
			return nil, fmt.Errorf("invalid search path reference %q", reference)
		}
	}
	var patterns []string
	if filepath.IsAbs(reference) {
		patterns = append(patterns, reference)
	} else {
		if !searchOnly {
			patterns = append(patterns, filepath.Join(baseDir, reference))
		}
		for _, dir := range filepath.SplitList(os.Getenv("JAVA_SRC_PATH")) {
			if dir != "" {
				patterns = append(patterns, filepath.Join(dir, reference))
			}
		}
	}
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil || len(matches) > 0 {
			return matches, err
		}
	}
	return nil, nil
}
