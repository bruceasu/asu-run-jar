# ajava

`ajava` runs Java source files and builds Java applications from the command line. It supports single-file scripts, multi-file source projects, Maven projects, and runnable JARs without requiring JBang.

## Features

- Run `.java`, `.jsh`, and `.jar` files with a selected local JDK.
- Compile Java 8 scripts and multi-file scripts with `javac`; use source-file launch mode on JDK 11+ when applicable.
- Declare script dependencies, source files, and resources with `//DEPS`, `//SOURCES`, and `//FILES` directives.
- Build regular or fat JARs, and package application images with `jlink` and `jpackage`.
- Generate IDE project files, Maven/Spring project starters, and a Java tool template.
- Export project dependencies or compact runtimes that include both `java` and `javac`.

## Requirements

- **To build ajava:** Go 1.25.1 or newer.
- **To run Java programs:** a local JDK. JDK 8 is supported for compile-and-run; `.jsh` scripts require JDK 9 or newer.
- **For Maven projects and transitive Maven dependencies:** Maven or a project Maven Wrapper.
- **To export a compact runtime:** JDK 9 or newer with `jlink`.
- **To build JARs:** `javac` and `jar` on PATH. Application images also need `jdeps`, `jlink`, and `jpackage`.

The `http` and `full` compact-runtime profiles require JDK 11 or newer because they include `java.net.http`.

## Install

Build the CLI from source:

```sh
go build -o ajava ./cmd/ajava
```

On Windows, use `go build -o ajava.exe ./cmd/ajava`.

## Quick start

Run Java source, JShell, or a JAR:

```sh
ajava run Main.java -- input.txt
ajava run script.jsh
ajava run app.jar -- input.txt
```

Choose a JDK by version or installation path:

```sh
ajava run --jdk 17 Main.java
ajava run --jdk /path/to/jdk-21 Main.java
```

Build a project or create starter files:

```sh
ajava build -src src -main app.Main -static
ajava ide vsc ./my-app
ajava project maven ./my-maven-app
ajava new Tool.java
```

IDE generation keeps existing configuration and source files and leaves the Git
index unchanged. The Spring Boot distribution and launch scripts under
`scripts/` are reference examples. They are separate from the Go CLI build.

## Script behavior

Put ajava options before the input file; arguments after the file are passed to
the application. Runs use the input file's directory as their working directory.
Quote paths containing spaces, including paths in directives:

```java
//SOURCES "helper sources/Helper.java"
//FILES config.properties
//COMPILE_OPTIONS -parameters
//RUNTIME_OPTIONS -Xmx256m
```

Directive names and values may be separated by spaces or tabs. Ordinary comments
are ignored. Local directive paths are relative to the declaring source file.
For `//SOURCES` and local `//DEPS`, `JAVA_SRC_PATH` supplies additional search
directories; `<path>` searches only those directories. See [running scripts](docs/running.md).
For `run`, declare resources and compiler/runtime options in the entry file;
`//SOURCES` and `//DEPS` are followed through included sources.

JShell scripts receive application arguments in `String[] args`, retain the
standard JShell imports, and exit after the script finishes. `--dry-run` prints
the launch command. Preparation can still resolve dependencies and compile
sources, but it does not copy resources into the script directory. Repeating a
run reuses identical files and reports a conflict if a mapped file has changed.

## Packaging dependencies

For a source project, choose a distribution layout:

```sh
# One JAR containing application classes and dependencies
ajava build -src src -main app.Main -static

# Application JAR with dependencies in bin/lib/
ajava build -src src -main app.Main -explib
java -jar bin/app.jar
```

Keep the JAR and its `lib/` directory together when distributing an external
dependency build. Plain source builds copy dependencies with `-explib` or
`-runtime`. Maven builds copy them automatically for ordinary JARs. Manifest
classpath entries support long lists and filenames containing spaces.

Source builds package only newly compiled classes and resources. Use `-nojar`
to keep compiled files in the `classes/` directory beside the source directory.
For `-runtime`, choose unused runtime and app-image paths. Packaging includes
the main JAR and its relative manifest `Class-Path` JARs. Existing runtime and
app-image directories are never cleared.

Fat JARs merge application and dependency service providers, remove obsolete
dependency signatures, and keep the first entry for duplicate classes or
resources, with application entries taking precedence. Invalid dependency JARs
and failed dependency copies return errors. A failed fat-JAR assembly preserves
an existing output JAR.

## Commands

| Command | Purpose |
|---------|---------|
| `ajava run <file.java\|file.jsh\|file.jar>` | Run a Java source file, JShell script, or JAR |
| `ajava build [options]` | Compile a source project and optionally package it |
| `ajava ide <vsc\|eclipse\|idea> [directory]` | Generate IDE project configuration |
| `ajava project <maven\|spring> [directory]` | Generate a Maven or Spring project |
| `ajava new <File.java>` | Generate a single-file Java tool template |
| `ajava export deps [options]` | Resolve and export project dependencies |
| `ajava export jdk [options]` | Export a compact runtime with a compiler |

Use `ajava --help` for the top-level usage and `ajava build -h` for build options.

## Development checks

```sh
go test ./...
go vet ./...
go build ./cmd/ajava
```

Regression tests cover directive parsing, paths with spaces, main-class
inference, manifest handling, JAR merging and failure handling, dependency
exports, and runner arguments. Tests requiring Java tools skip when those tools
are absent; put a full JDK on PATH to run them. The JShell integration test
requires JDK 9 or newer. Tests use temporary fixtures and do not download Maven
dependencies.

## Documentation

- [Running Java files and scripts](docs/running.md): JDK selection, script directives, dependencies, working directories, and run examples.
- [Building projects](docs/building.md): build options, project generation, dependency/runtime exports, packaging, and examples.
- [JBang reference](docs/jdk25-jbang.md): JBang directives and examples, with notes comparing its behavior to Java source-file launch.

## Examples

See [`examples/`](examples/) for sample projects and Java scripts.
