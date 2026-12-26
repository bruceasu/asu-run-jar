package ide

import (
	"fmt"
	"path/filepath"

	"github.com/bruceasu/asu-run-jar/internal/build"
)

func GenerateIdea(folder string) error {
	baseDir, err := prepareIDEProject(folder, filepath.Join(".idea", "libraries"))
	if err != nil {
		return err
	}

	// Create .idea/misc.xml
	miscPath := filepath.Join(baseDir, ".idea", "misc.xml")
	miscContent := `<?xml version="1.0" encoding="UTF-8"?>
<project version="4">
  <component name="ProjectRootManager" version="2">
    <output url="file://$PROJECT_DIR$/classes" />
  </component>
</project>`
	if err := writeIDEFile(miscPath, miscContent); err != nil {
		return fmt.Errorf("failed to write misc.xml: %w", err)
	}

	libraryPath := filepath.Join(baseDir, ".idea", "libraries", "lib.xml")
	libraryContent := `<?xml version="1.0" encoding="UTF-8"?>
<component name="libraryTable">
  <library name="lib">
    <CLASSES>
      <jarDirectory url="file://$PROJECT_DIR$/lib" recursive="true" />
    </CLASSES>
    <JAVADOC />
    <SOURCES />
  </library>
</component>`
	if err := writeIDEFile(libraryPath, libraryContent); err != nil {
		return fmt.Errorf("failed to write library config: %w", err)
	}

	// Create .idea/modules.xml
	modulesPath := filepath.Join(baseDir, ".idea", "modules.xml")
	modulesContent := `<?xml version="1.0" encoding="UTF-8"?>
<project version="4">
  <component name="ProjectModuleManager">
    <modules>
      <module fileurl="file://$PROJECT_DIR$/.idea/JavaProject.iml" filepath="$PROJECT_DIR$/.idea/JavaProject.iml" />
    </modules>
  </component>
</project>`
	if err := writeIDEFile(modulesPath, modulesContent); err != nil {
		return fmt.Errorf("failed to write modules.xml: %w", err)
	}

	// Create .idea/JavaProject.iml
	imlPath := filepath.Join(baseDir, ".idea", "JavaProject.iml")
	imlContent := `<?xml version="1.0" encoding="UTF-8"?>
<module type="JAVA_MODULE" version="4">
  <component name="NewModuleRootManager" inherit-compiler-output="true">
    <exclude-output />
    <content url="file://$PROJECT_DIR$">
      <sourceFolder url="file://$PROJECT_DIR$/src" isTestSource="false" />
    </content>
    <orderEntry type="inheritedJdk" />
    <orderEntry type="sourceFolder" forTests="false" />
    <orderEntry type="library" name="lib" level="project" />
  </component>
</module>`
	if err := writeIDEFile(imlPath, imlContent); err != nil {
		return fmt.Errorf("failed to write JavaProject.iml: %w", err)
	}

	build.Info("Generated IntelliJ IDEA Java project settings in %s", baseDir)

	if err := build.EnsureGitSetup(baseDir); err != nil {
		build.Info("[GIT] %v", err)
	}
	return nil
}
