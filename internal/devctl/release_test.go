package devctl_test

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

type releaseStep struct {
	Name, Shell, Run, ID string
	Uses                 yaml.Node
	With, Env            map[string]string
}

type releaseJob struct {
	Needs, If            string
	RunsOn               string `yaml:"runs-on"`
	Permissions, Outputs map[string]string
	Steps                []releaseStep
}

func releaseJobs(t *testing.T) map[string]releaseJob {
	t.Helper()
	data, err := os.ReadFile("../../.github/workflows/release.yml")
	require.NoError(t, err)
	var wf struct {
		Name, Concurrency string
		On                map[string]map[string][]string
		Permissions       map[string]string
		Jobs              map[string]releaseJob
	}
	// Reject added controls such as step-level if and continue-on-error.
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	require.NoError(t, decoder.Decode(&wf))
	assert.Equal(t, map[string]map[string][]string{
		"push": {"tags": {"v[0-9]+.[0-9]+.[0-9]+"}},
	}, wf.On, "only version tag pushes")
	assert.Equal(t, "release-${{ github.ref }}", wf.Concurrency)
	assert.Equal(t, map[string]string{}, wf.Permissions)
	assert.NotContains(t, strings.ToLower(string(data)), "publish")
	assert.NotContains(t, strings.ToLower(string(data)), "secrets")
	require.Len(t, wf.Jobs, 2)
	require.Len(t, wf.Jobs["build"].Steps, 6)
	require.Len(t, wf.Jobs["draft"].Steps, 2)
	return wf.Jobs
}

func TestReleaseWorkflow(t *testing.T) {
	t.Parallel()
	jobs := releaseJobs(t)
	assert.Equal(t, map[string]string{
		"contents": "read", "actions": "read", "attestations": "write", "id-token": "write",
	}, jobs["build"].Permissions, "build permissions")
	assert.Equal(t, map[string]string{"contents": "write"}, jobs["draft"].Permissions, "draft permissions")
	assert.Equal(t, "build", jobs["draft"].Needs)
	for name, job := range jobs {
		assert.Equal(t, "ubuntu-latest", job.RunsOn, name)
		for _, step := range job.Steps {
			assert.NotContains(t, step.Run, "${{", "expressions belong in env")
		}
	}
}

func TestReleaseBuildContract(t *testing.T) {
	t.Parallel()
	jobs := releaseJobs(t)
	b := jobs["build"].Steps
	d := jobs["draft"].Steps
	var actions []string
	for _, step := range []releaseStep{b[0], b[2], b[4], b[5], d[0]} {
		assert.Empty(t, step.Run)
		assert.Empty(t, step.Env)
		actions = append(actions, step.Uses.Value+" "+step.Uses.LineComment)
	}
	assert.Equal(t, []string{
		"actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1",
		"actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5 # v7.1.0",
		"actions/attest@1e69f48acb82d1966a394da916b4c1698aa569d6 # v4.2.2",
		"actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2",
		"actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333 # v8.0.2",
	}, actions, "review each action and its version together")
	assert.Equal(t, map[string]string{"fetch-depth": "0", "persist-credentials": "false"}, b[0].With)
	assert.Equal(t, map[string]string{"go-version-file": "go.mod", "cache": "false"}, b[2].With)
	assert.Equal(t, map[string]string{"subject-path": "dist/*", "create-storage-record": "false"}, b[4].With)
	assert.Empty(t, b[3].Env)
	assert.Empty(t, b[3].Shell, "keep the default shell's stop-on-error behavior")
	assert.Equal(t, `test "$(go env GOVERSION)" = "$(awk '$1 == "toolchain" {print $2}' go.mod)"
config=github.com/abanna/herdr-agentisan/internal/config
mkdir bin dist
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o bin/ \
  -ldflags "-X $config.Version=${GITHUB_REF_NAME#v} -X $config.Commit=$GITHUB_SHA" \
  ./cmd/herdr-agentisan ./cmd/devctl
tar --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner \
  -czf dist/herdr-agentisan_linux_amd64.tar.gz bin herdr-plugin.toml claude-plugin roles
cd dist && sha256sum -- *.tar.gz > SHA256SUMS`, strings.TrimSpace(b[3].Run))
}

// A retry uses the original event and SHA. A draft-only retry must use
// the artifact ID from the successful build, even on a later attempt.
func TestReleaseRetryAfterCI(t *testing.T) {
	t.Parallel()
	jobs := releaseJobs(t)
	build, draft := jobs["build"], jobs["draft"]
	assert.Empty(t, build.If)
	assert.Empty(t, draft.If)
	assert.NotContains(t, build.Steps[1].Run, "RUN_ATTEMPT")
	assert.Equal(t, "upload", build.Steps[5].ID)
	assert.Equal(t, map[string]string{
		"name": "dist-${{ github.run_attempt }}", "path": "dist", "if-no-files-found": "error",
	}, build.Steps[5].With)
	assert.Equal(t, map[string]string{"artifact": "${{ steps.upload.outputs.artifact-id }}"}, build.Outputs)
	assert.Equal(t, map[string]string{"artifact-ids": "${{ needs.build.outputs.artifact }}"}, draft.Steps[0].With)
}

// Review every command with contents: write, including those before create.
func TestReleaseDraftOnly(t *testing.T) {
	t.Parallel()
	save := releaseJobs(t)["draft"].Steps[1]
	assert.Contains(t, save.Name, "Create a draft")
	assert.Equal(t, "bash", save.Shell)
	assert.Equal(t, map[string]string{"GH_TOKEN": "${{ github.token }}", "GH_REPO": "${{ github.repository }}"}, save.Env)
	assert.Equal(t, `trap 'echo "::error::Cannot confirm the tag still points to this commit."' ERR
gh api "repos/$GH_REPO/commits/tags/$GITHUB_REF_NAME" | jq -e '.sha == env.GITHUB_SHA'
trap 'echo "::error::Check for an existing release or draft for this tag."' ERR
gh api --paginate --slurp 'repos/{owner}/{repo}/releases?per_page=100' |
  jq -e 'all(.[][]; .tag_name != env.GITHUB_REF_NAME)'
trap - ERR
gh release create "$GITHUB_REF_NAME" --verify-tag --draft --generate-notes -- \
  herdr-agentisan_linux_amd64.tar.gz SHA256SUMS`, strings.TrimSpace(save.Run))
}

func TestReleaseGuardDiagnostics(t *testing.T) {
	t.Parallel()
	guard := releaseJobs(t)["build"].Steps[1]
	assert.Equal(t, "bash", guard.Shell)
	assert.Equal(t, map[string]string{"CREATED": "${{ github.event.created }}", "GH_TOKEN": "${{ github.token }}"}, guard.Env)
	const stub = `
git() { [[ $* == "merge-base --is-ancestor abc refs/remotes/origin/main" && $CASE != branch ]]; }
gh() {
  case "$*" in
    "api repos/acme/tool/actions/workflows/ci.yml/runs?event=push&branch=main&head_sha=abc&per_page=1")
      jq -n '{workflow_runs:[{id:7, event:"push", head_branch:"main", head_sha:"abc",
        status:"completed", conclusion:(if env.CASE=="pending" then null else "success" end)}]}' ;;
    "api repos/acme/tool/actions/runs/7/jobs?per_page=100")
      jq -n '{jobs:(["lint","test","security","docs","tidy","hooks","modernize"] - [env.CASE] |
        map({name:., head_sha:"abc", status:"completed",
          conclusion:(if env.CASE=="one_skipped" and .=="lint" then "skipped" else env.RESULT end)}))}' ;;
    *) return 1 ;;
  esac
}
`
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(dir+"/herdr-plugin.toml", []byte("version = \"1.2.3\"\n"), 0o600))
	for _, tc := range []struct{ name, override, reason string }{
		{"update", "CREATED=false", "new version tag"},
		{"unprotected", "GITHUB_REF_PROTECTED=false", "Protect v*"},
		{"writer", "GITHUB_ACTOR=writer", "owner"},
		{"branch", "", "commit on main"},
		{"mismatch", "GITHUB_REF_NAME=v2.0.0", "herdr-plugin.toml"},
		{"pending", "", "CI must pass"},
		{"skipped", "RESULT=skipped", "CI must pass"},
		{"one_skipped", "", "CI must pass"},
		{"cancelled", "RESULT=cancelled", "CI must pass"},
		{"lint", "", "CI must pass"},
		{"test", "", "CI must pass"},
		{"security", "", "CI must pass"},
		{"docs", "", "CI must pass"},
		{"tidy", "", "CI must pass"},
		{"hooks", "", "CI must pass"},
		{"modernize", "", "CI must pass"},
		{"retry", "GITHUB_RUN_ATTEMPT=2", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := []string{
				"CASE=" + tc.name, "CREATED=true", "GITHUB_REF_PROTECTED=true", "GITHUB_ACTOR=acme",
				"GITHUB_REPOSITORY_OWNER=acme", "GITHUB_REPOSITORY=acme/tool", "GITHUB_SHA=abc",
				"GITHUB_REF_NAME=v1.2.3", "RESULT=success",
			}
			if tc.override != "" {
				env = append(env, tc.override)
			}
			out, err := runShardShell(t, dir, stub+guard.Run, env...)
			if tc.reason == "" {
				require.NoError(t, err, out)
				return
			}
			require.Error(t, err)
			assert.Contains(t, out, "::error::")
			assert.Contains(t, out, tc.reason)
		})
	}
}
