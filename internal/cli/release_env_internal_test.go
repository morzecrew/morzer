package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// envRelease is a release named demo whose secrets deliver variables to the
// services given, one secret a service.
func envRelease(services map[string]string) (domain.Release, domain.SecretSchema) {
	rel := domain.Release{Manifest: domain.Manifest{Metadata: domain.Metadata{Name: "demo"}}}
	var schema domain.SecretSchema
	for service, variable := range services {
		schema.Secrets = append(schema.Secrets, domain.SecretDeclaration{
			Name: service + "_secret", Env: variable, Services: []string{service},
		})
	}
	return rel, schema
}

// A service defined in a file verify could not read, behind an include it
// does not follow, is not known to name no env file (#464).
func TestTheEnvFileChecksSkipAServiceTheReadFilesDoNotDefine(t *testing.T) {
	rel, schema := envRelease(map[string]string{"app": "PW"})
	read := ports.BundleFiles{NamesEnvFiles: true, ServicesPartial: true, Services: []string{"db"}}
	assert.Empty(t, envFileProblems(rel, schema, read, ""))
}

// Only the whole path naming the variable is the env file the manager writes:
// one built around it, such as a backup beside it, is another file (#464).
func TestOnlyTheExactReferenceIsTheManagedEnvFile(t *testing.T) {
	rel, schema := envRelease(map[string]string{"app": "PW"})
	for _, path := range []string{"${DEMO_ENV_FILE_APP}.bak", "./${DEMO_ENV_FILE_APP}", "${DEMO_ENV_FILE_APP:-x}"} {
		read := ports.BundleFiles{NamesEnvFiles: true, Services: []string{"app"}, EnvFiles: map[string][]ports.EnvFileEntry{
			"app": {{Path: path, Variables: []string{"DEMO_ENV_FILE_APP"}}},
		}}
		assert.Contains(t, envFileProblems(rel, schema, read, ""),
			`service "app" takes a secret as a variable, and no Compose file names DEMO_ENV_FILE_APP as its env_file`, path)
	}
	for _, path := range []string{"${DEMO_ENV_FILE_APP}", "$DEMO_ENV_FILE_APP"} {
		read := ports.BundleFiles{NamesEnvFiles: true, Services: []string{"app"}, EnvFiles: map[string][]ports.EnvFileEntry{
			"app": {{Path: path, Variables: []string{"DEMO_ENV_FILE_APP"}}},
		}}
		assert.Empty(t, envFileProblems(rel, schema, read, ""), path)
	}
}

// format: raw and required: false are refused on any entry naming a managed
// env file, not only the service's own (#464).
func TestARawReadOfAnotherServicesEnvFileIsRefused(t *testing.T) {
	rel, schema := envRelease(map[string]string{"app": "PW", "db": "DB_PW"})
	read := ports.BundleFiles{NamesEnvFiles: true, Services: []string{"app", "db"}, EnvFiles: map[string][]ports.EnvFileEntry{
		"app": {{Path: "${DEMO_ENV_FILE_APP}"}, {Path: "${DEMO_ENV_FILE_DB}", Raw: true}},
		"db":  {{Path: "${DEMO_ENV_FILE_DB}"}, {Path: "${DEMO_ENV_FILE_APP}", Optional: true}},
	}}
	problems := envFileProblems(rel, schema, read, "")
	assert.Contains(t, problems, `service "app" reads DEMO_ENV_FILE_DB with format: raw, which keeps the quotes the env file is written with`)
	assert.Contains(t, problems, `service "db" reads DEMO_ENV_FILE_APP with required: false, which starts it without its secret while the file is missing`)
}

// What an extends verify cannot follow could set a delivered variable, so a
// service that takes an env secret and extends one is refused rather than
// accepted unread (#464).
func TestAnUnfollowedExtendsOnAnEnvServiceIsRefused(t *testing.T) {
	rel, schema := envRelease(map[string]string{"app": "PW"})
	read := ports.BundleFiles{
		NamesEnvFiles: true, Services: []string{"app", "web"}, ExtendsUnread: []string{"app", "web"},
		EnvFiles: map[string][]ports.EnvFileEntry{"app": {{Path: "${DEMO_ENV_FILE_APP}"}}},
	}
	problems := envFileProblems(rel, schema, read, "")
	assert.Len(t, problems, 1, "web takes no env secret, so its extends is no concern here")
	assert.Contains(t, problems[0], `service "app" extends a service in a file verify cannot read`)
}

// Compose applies env files in order and a later one wins, so a file after
// the managed one that sets a delivered variable replaces the secret (#464).
func TestAnEnvFileAfterTheManagedOneMayNotSetItsVariables(t *testing.T) {
	rel, schema := envRelease(map[string]string{"app": "PW", "db": "PW"})
	check := func(after ...ports.EnvFileEntry) []string {
		read := ports.BundleFiles{NamesEnvFiles: true, Services: []string{"app", "db"}, EnvFiles: map[string][]ports.EnvFileEntry{
			"app": append([]ports.EnvFileEntry{
				{Path: "./before.env", Read: true, Names: []string{"PW"}}, {Path: "${DEMO_ENV_FILE_APP}"},
			}, after...),
			"db": {{Path: "${DEMO_ENV_FILE_DB}"}},
		}}
		return envFileProblems(rel, schema, read, "")
	}
	assert.Empty(t, check(), "a file before the managed one loses to it")
	assert.Empty(t, check(ports.EnvFileEntry{Path: "./after.env", Read: true, Names: []string{"LOG"}}))
	assert.Contains(t, check(ports.EnvFileEntry{Path: "./after.env", Read: true, Names: []string{"PW"}}),
		`service "app" reads ./after.env after its env file, and it sets PW, which replaces secret "app_secret"`)
	assert.Contains(t, check(ports.EnvFileEntry{Path: "${ELSEWHERE}/x.env"}),
		`service "app" reads ${ELSEWHERE}/x.env after its env file, which verify cannot read to see whether it sets a delivered variable`)
	assert.Contains(t, check(ports.EnvFileEntry{Path: "${DEMO_ENV_FILE_DB}"}),
		`service "app" reads DEMO_ENV_FILE_DB after its env file, and it sets PW, which replaces secret "app_secret"`)
}
