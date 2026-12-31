package pluginkit

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"crs/utils"
)

// What a file is for, going by its path alone. It is for what a plugin
// shouldn't leave to a model's judgment: that a PR changes what CI runs is a
// fact, whether or not the model thought it worth a mention. These know the
// common names and can't know them all, so only a match says something.

// Paths are the paths of the file, before and after for one the PR moved, as
// they are on disk: Name can be in quotes.
func (f DiffFile) Paths() []string {
	paths := []string{utils.GitPath(f.Name)}
	if f.OldName != "" {
		paths = append(paths, utils.GitPath(f.OldName))
	}
	return paths
}

// TouchesPath reports whether match holds for one of the file's Paths: a CI
// workflow moved out of the way is a change to CI like any other.
func (f DiffFile) TouchesPath(match func(path string) bool) bool {
	return slices.ContainsFunc(f.Paths(), match)
}

// Submodule reports whether the file is a git submodule: another repository's
// code, of which the diff shows only the commit.
func (f DiffFile) Submodule() bool { return slices.Contains(f.Notes, "submodule") }

// Unreadable reports whether the diff leaves a change to the file out of sight
// that could matter: a binary, a change of mode, or one the diff gives no text
// and no reason for. A plain rename or deletion isn't one, since that is all
// there is to it, and neither is an empty new file, nor a picture, a font or
// the like, which nothing runs.
func (f DiffFile) Unreadable() bool {
	if f.HasText() {
		return false
	}
	has := func(prefix string) bool {
		return slices.ContainsFunc(f.Notes, func(note string) bool { return strings.HasPrefix(note, prefix) })
	}
	switch {
	case has("mode changed"), has("executable"):
		return true
	case has("deleted"):
		return false
	default:
		media := mediaExtensions[strings.ToLower(path.Ext(utils.GitPath(f.Name)))]
		return !media && (has("binary") || len(f.Notes) == 0)
	}
}

// IsTestPath reports whether the file at p is a test, or something only tests
// use, going by its name and directories.
func IsTestPath(p string) bool {
	return testName.MatchString(path.Base(p)) ||
		slices.ContainsFunc(strings.Split(path.Dir(p), "/"), func(dir string) bool { return testDirs[dir] })
}

// IsLockfile reports whether p is a package manager's lockfile: the exact
// versions it installs, which a tool writes.
func IsLockfile(p string) bool { return lockfiles[path.Base(p)] }

// IsDependencyFile reports whether p says which code from elsewhere the
// repository uses, or where it is fetched from: a package manager's manifest,
// lockfile or settings, or that code itself where it is kept in the
// repository.
func IsDependencyFile(p string) bool {
	return IsLockfile(p) || manifests[path.Base(p)] || manifestPattern.MatchString(p)
}

// IsCredentialFile reports whether p is a file that holds credentials, by its
// name: an environment file, a private key, a password file.
func IsCredentialFile(p string) bool { return credentialPattern.MatchString(p) }

// IsPipelineFile reports whether p says what CI, a build, a release or a
// deployment runs, or what a tool runs by itself on the machine of whoever
// checks the repository out.
func IsPipelineFile(p string) bool { return pipelines[path.Base(p)] || pipelinePattern.MatchString(p) }

// IsSchemaFile reports whether p defines the shape of stored data, or changes
// it: a database schema or a migration.
func IsSchemaFile(p string) bool { return schemas[path.Base(p)] || schemaPattern.MatchString(p) }

// IsInterfaceFile reports whether p defines an interface for other programs to
// be written against: an API description, a protocol or a message format.
func IsInterfaceFile(p string) bool { return interfacePattern.MatchString(p) }

// SourceNamed matches the paths of source files that one of the words, given in
// lower case, is in as a word of its own: "auth" is in "api/auth.go",
// "useAuth.ts" and "OAuthClient.java", and not in "authors.go". Tests and
// documentation about the thing don't count.
func SourceNamed(words ...string) func(p string) bool {
	var titled, upper []string
	for _, word := range words {
		titled = append(titled, strings.ToUpper(word[:1])+word[1:])
		upper = append(upper, strings.ToUpper(word))
	}
	any := func(words []string) string { return "(?:" + strings.Join(words, "|") + ")" }
	pattern := regexp.MustCompile(`(?:(?:^|[^A-Za-z])` + any(words) + `|` + any(titled) + `|(?:^|[^A-Z])` + any(upper) + `)(?:$|[^a-z])`)
	return func(p string) bool {
		return pattern.MatchString(p) && !IsTestPath(p) && !proseExtensions[strings.ToLower(path.Ext(p))]
	}
}

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, name := range names {
		m[name] = true
	}
	return m
}

var (
	lockfiles = set("package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb",
		"deno.lock", "go.sum", "go.work.sum", "Cargo.lock", "poetry.lock", "Pipfile.lock", "uv.lock", "pdm.lock",
		"Gemfile.lock", "gems.locked", "composer.lock", "mix.lock", "pubspec.lock", "Podfile.lock", "Package.resolved",
		"Cartfile.resolved", "packages.lock.json", "paket.lock", "gradle.lockfile", "flake.lock", "stack.yaml.lock",
		"MODULE.bazel.lock", ".terraform.lock.hcl", "Chart.lock")

	manifests = set(
		"go.mod", "go.work",
		"package.json", ".npmrc", ".yarnrc", ".yarnrc.yml", "pnpm-workspace.yaml", ".pnpmfile.cjs", "bunfig.toml",
		"deno.json", "deno.jsonc", "bower.json",
		"pyproject.toml", "setup.py", "setup.cfg", "Pipfile", "uv.toml", "pip.conf", "environment.yml", "environment.yaml",
		"Cargo.toml", "Gemfile", "gems.rb", "composer.json", "mix.exs", "pubspec.yaml", "Podfile", "Cartfile", "Package.swift",
		"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts", "libs.versions.toml",
		"gradle-wrapper.properties", "gradle-wrapper.jar", "build.sbt",
		"packages.config", "Directory.Packages.props", "nuget.config", "NuGet.Config", "paket.dependencies",
		"stack.yaml", "cabal.project", "Project.toml", "Manifest.toml", "conanfile.txt", "conanfile.py", "vcpkg.json",
		"MODULE.bazel", "WORKSPACE", "WORKSPACE.bazel", "flake.nix", "Chart.yaml", "Cask", "Eask", ".gitmodules")
	manifestPattern = regexp.MustCompile(`(?:^|/)(?:` +
		`(?:requirements|constraints)[^/]*\.(?:txt|in)|requirements/[^/]+\.(?:txt|in)|` +
		`[^/]+\.(?:gemspec|csproj|fsproj|vbproj|cabal)|\.cargo/config(?:\.toml)?)$|` +
		`^vendor/|(?:^|/)(?:node_modules|third_party)/`)

	credentialPattern = regexp.MustCompile(`(?:^|/)(?:\.env(?:\.[^/]+)?|[^/]+\.(?:pem|key|p12|pfx|jks|keystore)|id_(?:rsa|ecdsa|ed25519)|\.netrc|\.pgpass|\.htpasswd)$`)

	pipelines = set(
		".gitlab-ci.yml", ".travis.yml", "appveyor.yml", ".appveyor.yml", "azure-pipelines.yml", "bitbucket-pipelines.yml",
		".drone.yml", ".woodpecker.yml", "cloudbuild.yaml", "cloudbuild.yml", "buildspec.yml", "Jenkinsfile",
		"action.yml", "action.yaml", "CODEOWNERS", "renovate.json", "renovate.json5", ".renovaterc", ".renovaterc.json",
		".goreleaser.yml", ".goreleaser.yaml", ".releaserc", ".releaserc.json", "semantic-release.config.js",
		"Procfile", "fly.toml", "vercel.json", "netlify.toml", "render.yaml", "wrangler.toml", "wrangler.jsonc",
		"serverless.yml", "serverless.yaml", "Pulumi.yaml", "cdk.json", "skaffold.yaml", "helmfile.yaml", "Vagrantfile",
		".pre-commit-config.yaml", "lefthook.yml", "lefthook.yaml", ".envrc", ".mcp.json")
	pipelinePattern = regexp.MustCompile(`(?:^|/)(?:` +
		// Directories whose every file counts.
		`(?:\.github/(?:workflows|actions)|\.gitlab|\.circleci|\.buildkite|\.woodpecker|\.teamcity|\.semaphore|\.husky|\.githooks|` +
		`\.devcontainer|k8s|kubernetes|helm|terraform|ansible|deploy|deployment|fastlane)/.+|` +
		`\.github/dependabot\.ya?ml|\.claude/settings(?:\.local)?\.json|\.vscode/tasks\.json|` +
		`(?:Docker|Container)file(?:\.[^/]+)?|[^/]+\.(?:[Dd]ockerfile|tf|tfvars|tf\.json)|(?:docker-)?compose(?:\.[^/]+)?\.ya?ml` +
		`)$`)

	schemas       = set("schema.prisma", "schema.sql", "schema.rb", "structure.sql")
	schemaPattern = regexp.MustCompile(`(?:^|/)(?:migrations?|migrate|alembic/versions)/.+`)

	interfacePattern = regexp.MustCompile(`(?:^|/)(?:[^/]+\.(?:proto|thrift|avsc|capnp|graphqls?|wsdl|xsd)|(?:[^/]+[.-])?(?:openapi|swagger|asyncapi)(?:[.-][^/]+)?\.(?:ya?ml|json))$`)

	// testName matches the test naming conventions of the common languages; a
	// name like ABTest.java or ABTests.kt is left alone, since it may well be
	// production code about experiments.
	testName = regexp.MustCompile(`^(?:test_.+\.py|conftest\.py|.+_test\.(?:go|py|rb|exs|dart|cc|cpp)|.+_spec\.rb|.+(?:\.(?:test|spec|e2e|cy)|_test)\.[cm]?[jt]sx?|.+_unittest\.(?:cc|cpp)|.+-tests?\.el|.*[a-z0-9]Tests\.(?:java|kt|cs|swift|php)|.+\.snap)$`)
	testDirs = set("test", "tests", "__tests__", "testdata", "e2e", "__snapshots__")

	proseExtensions = set(".md", ".markdown", ".rst", ".adoc", ".txt")

	mediaExtensions = set(".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".heic", ".bmp", ".tif", ".tiff", ".ico", ".icns",
		".woff", ".woff2", ".ttf", ".otf", ".eot", ".mp3", ".mp4", ".m4a", ".wav", ".ogg", ".flac", ".webm", ".mov", ".pdf")
)
