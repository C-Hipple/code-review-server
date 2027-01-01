package pluginkit

import (
	"slices"
	"testing"
)

func TestWhatAPathIsFor(t *testing.T) {
	kinds := []struct {
		name string
		is   func(string) bool
	}{
		{"lockfile", IsLockfile}, {"dependency", IsDependencyFile}, {"pipeline", IsPipelineFile},
		{"schema", IsSchemaFile}, {"interface", IsInterfaceFile}, {"credential", IsCredentialFile},
	}
	for path, want := range map[string][]string{
		"go.mod":                               {"dependency"},
		"tools/go.sum":                         {"lockfile", "dependency"},
		"bun_client/bun.lock":                  {"lockfile", "dependency"},
		"bun_client/frontend/package.json":     {"dependency"},
		"requirements-dev.txt":                 {"dependency"},
		"requirements/base.in":                 {"dependency"},
		"src/App/App.csproj":                   {"dependency"},
		".cargo/config.toml":                   {"dependency"},
		"vendor/modules.txt":                   {"dependency"},
		"web/node_modules/left-pad/index.js":   {"dependency"},
		".gitmodules":                          {"dependency"},
		".github/workflows/ci.yml":             {"pipeline"},
		".github/actions/setup/run.sh":         {"pipeline"},
		".github/dependabot.yml":               {"pipeline"},
		"tools/lint/action.yml":                {"pipeline"},
		".github/CODEOWNERS":                   {"pipeline"},
		"Dockerfile":                           {"pipeline"},
		"build/Dockerfile.release":             {"pipeline"},
		"api.dockerfile":                       {"pipeline"},
		"docker-compose.override.yml":          {"pipeline"},
		"compose.yaml":                         {"pipeline"},
		"infra/main.tf":                        {"pipeline"},
		"deploy/web/service.yaml":              {"pipeline"},
		".husky/pre-commit":                    {"pipeline"},
		".claude/settings.json":                {"pipeline"},
		"db/migrate/20260101_add_users.rb":     {"schema"},
		"app/migrations/0007_auto.py":          {"schema"},
		"prisma/schema.prisma":                 {"schema"},
		"api/v1/users.proto":                   {"interface"},
		"docs/openapi.yaml":                    {"interface"},
		"public-openapi.v2.json":               {"interface"},
		"web/schema.graphql":                   {"interface"},
		".env":                                 {"credential"},
		"web/.env.production":                  {"credential"},
		"certs/server.key":                     {"credential"},
		"src/keys.go":                          nil,
		"docs/monkey.md":                       nil,
		"main.go":                              nil,
		"package.json.md":                      nil,
		"docs/requirements.md":                 nil,
		"app/vendor/models.py":                 nil,
		"src/components/charts/Bar.tsx":        nil,
		".github/ISSUE_TEMPLATE/bug.md":        nil,
		"docs/deploy.md":                       nil,
		"server/deployment.go":                 nil,
		"internal/dockerfile/parse.go":         nil,
		"database/migrations.go":               nil,
		"cmd/compose/main.go":                  nil,
		"bun_client/frontend/src/workflows.ts": nil,
		"proto.go":                             nil,
	} {
		var got []string
		for _, kind := range kinds {
			if kind.is(path) {
				got = append(got, kind.name)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s is %v, want %v", path, got, want)
		}
	}
}

func TestSourceNamed(t *testing.T) {
	auth := SourceNamed("auth", "login", "jwt", "permissions")
	for path, want := range map[string]bool{
		"api/auth.go":             true,
		"auth/session.go":         true,
		"src/useAuth.ts":          true,
		"OAuthClient.java":        true,
		"HTTPAuth.swift":          true,
		"api/oauth2.py":           false, // a word of its own, not one it ends
		"JWTUtils.java":           true,
		"users/permissions.py":    true,
		"web/LoginForm.tsx":       true,
		"api/AUTH_RULES.yml":      true,
		"authors.go":              false,
		"docs/authoring.go":       false,
		"src/Author.java":         false,
		"blogin.go":               false,
		"docs/auth.md":            false,
		"api/auth_test.go":        false,
		"tests/auth/fixtures.py":  false,
		"src/LoginForm.test.tsx":  false,
		"server/unauthorised.go":  false,
		"internal/authorship.sql": false,
	} {
		if auth(path) != want {
			t.Errorf("%s: %v, want %v", path, !want, want)
		}
	}
}

// TestUnreadable: a change without text matters when something could run it, or
// when nobody can say what it is.
func TestUnreadable(t *testing.T) {
	for name, tt := range map[string]struct {
		diff string
		want bool
	}{
		"text":                 {"--- a/run.sh\n+++ b/run.sh\n@@ -1 +1 @@\n-a\n+b\n", false},
		"a binary":             {"index 1..2 100644\nBinary files a/run.sh and b/run.sh differ\n", true},
		"a new binary":         {"new file mode 100755\nBinary files /dev/null and b/run.sh differ\n", true},
		"a change of mode":     {"old mode 100644\nnew mode 100755\n", true},
		"nothing said":         {"", true},
		"a deleted binary":     {"deleted file mode 100755\nBinary files a/run.sh and /dev/null differ\n", false},
		"an empty new file":    {"new file mode 100644\nindex 0000000..e69de29\n", false},
		"an empty new program": {"new file mode 100755\nindex 0000000..e69de29\n", true},
		"a rename":             {"similarity index 100%\nrename from old.sh\nrename to run.sh\n", false},
		"a rename and a mode":  {"old mode 100644\nnew mode 100755\nsimilarity index 100%\nrename from old.sh\nrename to run.sh\n", true},
	} {
		files := ParseDiff("diff --git a/run.sh b/run.sh\n" + tt.diff)
		if len(files) != 1 || files[0].Unreadable() != tt.want {
			t.Errorf("%s: %+v, want unreadable %v", name, files, tt.want)
		}
	}
	for diff, want := range map[string]bool{
		"diff --git a/logo.PNG b/logo.PNG\nindex 1..2 100644\nBinary files a/logo.PNG and b/logo.PNG differ\n":            false,
		"diff --git a/logo.png b/logo.png\nnew file mode 100755\nBinary files /dev/null and b/logo.png differ\n":          true,
		"diff --git a/logo.png b/logo.png\nold mode 100644\nnew mode 100755\n":                                            true,
		"diff --git a/a.svg b/a.svg\nnew file mode 100644\nBinary files /dev/null and b/a.svg differ\n":                   true,
		"diff --git a/x.woff2 b/x.woff2\nnew file mode 100644\nBinary files /dev/null and b/x.woff2 differ\n":             false,
		"diff --git a/tool.png b/tool\nsimilarity index 60%\nrename from tool.png\nrename to tool\nBinary files differ\n": true,
	} {
		if files := ParseDiff(diff); len(files) != 1 || files[0].Unreadable() != want {
			t.Errorf("%q: %+v, want unreadable %v", diff, files, want)
		}
	}
}

func TestSubmodule(t *testing.T) {
	files := ParseDiff("diff --git a/lib/x b/lib/x\nindex 1111111..2222222 160000\n--- a/lib/x\n+++ b/lib/x\n@@ -1 +1 @@\n-Subproject commit 1111111\n+Subproject commit 2222222\n" +
		"diff --git a/a.go b/a.go\nindex 1111111..2222222 100644\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-a\n+b\n")
	if len(files) != 2 || !files[0].Submodule() || files[1].Submodule() {
		t.Errorf("files = %+v", files)
	}
}

// TestAMovedFileIsBothPaths, and a name git would quote is read as it is on
// disk.
func TestAMovedFileIsBothPaths(t *testing.T) {
	moved := ParseDiff("diff --git a/.github/workflows/ci.yml b/old/ci.yml\nsimilarity index 100%\nrename from .github/workflows/ci.yml\nrename to old/ci.yml\n")
	if len(moved) != 1 || !moved[0].TouchesPath(IsPipelineFile) || moved[0].TouchesPath(IsDependencyFile) {
		t.Errorf("moved = %+v", moved)
	}
	odd := ParseDiff("diff --git \"a/.github/workflows/a\\nb.yml\" \"b/.github/workflows/a\\nb.yml\"\nold mode 100644\nnew mode 100755\n")
	if len(odd) != 1 || !slices.Equal(odd[0].Paths(), []string{".github/workflows/a\nb.yml"}) {
		t.Errorf("a name in quotes = %+v", odd)
	}
}
